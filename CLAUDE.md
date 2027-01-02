# flotila: notes for coding agents

flotila is a lightweight PaaS (think Heroku/Coolify) on HashiCorp Nomad. It
is one Go binary (API + embedded Svelte UI) with no database of its own: all
state lives in Nomad Variables. Read `docs/` (user docs,
full API in `docs/reference/api.md`; the site https://flotila.dev/) and
`DESIGN.md` (why things are the way they are) before larger changes; this
file is the short version plus the rules of the house.

## Working with the owner

- The owner writes Slovak: answer in Slovak. Code, comments, commit
  messages, README, docs, DESIGN and the UI text are English.
- Never commit or push without being asked. When work is done and verified,
  offer it ("commit a push?"). Commit messages end with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` (or your own model line).
- Every backend feature gets its UI counterpart in `web/` (the owner wants
  the UI kept in sync), plus docs (`docs/`: the guide page and the API list
  in `docs/reference/api.md`; README is only the intro and install),
  DESIGN (if design changed),
  and a row in `test/ha/README.md` results when tested on the HA cluster.
- Releases add a `CHANGELOG.md` entry (Breaking / action needed first,
  then features with issue numbers), matching the release notes.
- Do not touch a Nomad/Consul the owner runs on the default ports (4646,
  8500/8600/8300). Tests use their own ports (below).

## Several agents on one repo

More than one coding agent (on different machines and tools) works on this
repo at the same time. GitHub is the only shared state: an agent cannot see
another agent's working tree.

- `main` is protected: changes land through a pull request with green CI
  (the `ci.yml` jobs). Never push to `main`, never force-push it; the admin
  bypass is for the owner, not for agents.
- Planned work lives in GitHub issues (`gh issue list`): labels
  `area:*` for the part of the system, `needs-owner` for what waits on the
  owner (accounts, secrets, decisions: do not start those alone). Before
  starting, pick an open issue without an assignee, assign yourself
  (`gh issue edit N --add-assignee @me`) and comment with your branch, so
  no two agents take the same one. New ideas become issues, not lines
  in this file.
- Start every task with `git fetch` and a new branch from `origin/main`
  (`feat/…`, `fix/…`, `docs/…`). One task, one branch, one PR; the PR
  says `Closes #N` for its issue.
- Before opening or updating a PR, `git rebase origin/main` and rerun the
  checks for what you touched. Resolve conflicts in your branch; when the
  other side's change looks like it does the same thing as yours, stop and
  ask the owner instead of picking one.
- Look at open PRs (`gh pr list`) before starting: if another PR already
  touches the same area, ask before working on it in parallel.
- Keep PRs small and say in the description what was tested and how.
  Never merge your own PR unless the owner asks.
- Uncommitted work is invisible to the other agents. Commit (when the owner
  agrees) to your branch and push it, even unfinished, as a draft PR.
- Schema migrations (`internal/server/migrate.go`) are append-only and
  numbered by position: when two branches each add one, the second to merge
  must rebase and put its migration after the other's.

## Architecture in one screen

```
 DNS (edge DNS: A records of healthy edge nodes) / floating IP
        │
 edge: Caddy system job on nodes with meta flotila_edge=true; TLS via ACME,
        │ certs in Consul; routes = Nomad template over the Consul catalog
        ▼
 apps = Nomad service jobs (one job per app, one task group per service)

 flotila control plane (job "flotila", >= 2 replicas) ─► Nomad API ─► Variables (Raft)
 periodic jobs in namespace flotila-system: DB/app backups (restic), builds
 Raft snapshots: job flotila-snapshot in flotila-ops (install.sh only; read-only to flotila)
```

- **Stateless, off the data path.** If every control-plane replica dies,
  apps, routing, TLS and backups keep working; only changes stop.
- **Any replica serves any request.** Background loops (rollouts 5 s,
  watches 1 min, notify 20 s, build reconcile 10 s, autoscaling 30 s,
  uptime checks 10 s, webhooks 5 s, schedules 30 s) take check-and-set
  leases in Nomad Variables, so exactly one replica works on each item.
- **Reads may be stale** (`store.Stale`, any server) so the UI works without
  quorum; read from the leader (`nil` QueryOptions or `peekFresh`) when a
  record written a moment ago must be seen (users, tokens, templates, schema).
- **Secrets**: app env and DB passwords live in `nomad/jobs/<job id>`, which
  only that job's tasks read (workload identity). The API never returns env
  values (only `env_keys`); omitted `env` in a PUT keeps the stored values.
- **Add-ons**: the public name (API `/api/addons`, spec `addons:
  [{addon}]`, CLI `flotila addon`, Terraform `flotila_addon`, scope
  `addons`, UI `#/addons`) of what the code calls a database (`Database`,
  `DBLink`, var paths, job names, event kinds `db_*`). The same word in
  references (`depends_on: [{addon}]`, `queue.addon`, `previews.data:
  [{addon}]`, dashboard panels), answers (`"addon": <ID>`) and kinds
  (`"kind": "addon"`). Old keys (`databases`, `{db}`, `{database}`, scope
  `db`) still read (`app/addonkeys.go`).
- **IDs**: apps and databases are `<project>--<environment>--<name>`
  (old records: just the name). Projects list their environments.
- **The control plane talks to Nomad** via the task API socket with a
  narrow ACL policy (`deploy/acl/flotila-cp.hcl`: variables `flotila/*` and
  `nomad/jobs/*`, write in `default` and `flotila-system`, only
  list/read jobs in `flotila-ops`). No Nomad management token is stored in
  the cluster: the snapshot job saves with its workload identity (policies
  `deploy/acl/flotila-snapshot.hcl`, `snapshot-save` on its task `save`,
  and `flotila-snapshot-repo.hcl` on `restic`).

## Layout

```
cmd/flotila/          main.go (server), cli.go (flotila export|plan|apply),
                      devcli.go (login, apps, status, logs, exec, env, deploy, rollback, release)
internal/app          App, Service, Database, DBLink models, Normalize/Defaults/Validate
internal/auth         users, roles, passwords, sessions, tokens, TOTP
internal/compose      docker-compose -> flotila.yaml converter
internal/k8simport    Kubernetes manifests -> a compose document -> flotila.yaml
internal/store        Nomad Variables persistence (apps, dbs, projects, users, tokens,
                      notify, rollouts, watches, templates, schema + backups)
internal/render       App/Database -> Nomad job specs (service, db, backup, build, restore)
internal/server       HTTP API, auth, background loops, migrations, embedded UI (ui/)
internal/templates    one-click templates (builtin/*.yaml) + Expand
internal/registry     registry tag listing + "newest tag" policies (image watches)
internal/tui          flotila ui: the terminal UI (model, views, a client interface)
internal/yamlx        YAML 1.2 -> JSON (so env keys like Y/no stay strings), JSON -> YAML
web/                  Svelte 5 + Vite + Tailwind 4 UI; builds to internal/server/ui/dist
examples/hello        the demo app (own Go module: go test there; template `hello`)
docs/                 documentation site (VitePress, GitHub Pages via pages.yml)
terraform-provider-flotila/  separate Go module (terraform-plugin-framework)
deploy/               install.sh, bootstrap.sh (whole cluster over SSH), jobs/, acl/, caddy/
test/integration      dev Nomad + Consul for the integration test (run.sh)
test/ha               3-node docker-in-docker HA cluster + results table
test/bootstrap        systemd "VPS" containers to test bootstrap.sh
```

Key server files: `server.go` (routes, app PUT/GET/DELETE), `auth.go`
(`need(role, h)` middleware: auth, roles, project scope, read-only guard,
audit), `patch.go`, `iac.go` (export/plan/apply), `rollouts.go`,
`watches.go`, `uptime.go`, `statuspages.go`, `events.go`, `mcp.go`, `templates.go`, `cron.go`, `registries.go`, `sso.go`, `twofa.go`, `previews.go`, `builds.go` (git builds,
webhooks, reconcile), `dbs.go`, `restore.go`, `notify.go`, `migrate.go`.
`s.internal(...)` calls the API's own handlers in-process (IaC, templates and
environment copy reuse the normal create/update paths so validation and
scoping are identical).

## Features (all on main)

Projects → environments → apps (image or git build via BuildKit: Dockerfile or Railpack
without one, `source.builder`, docs/guide/builds.md; BuildKit cache in the build registry `<app>:buildcache`, `source.cache`, `no_cache` rebuilds; config in the repository: `source.config_path`, applied with each build through putApp, `app/repoconfig.go`, `server/repoconfig.go`; static sites: `source.static`,
a generated Dockerfile with Caddy, `app/static.go`, `render/static.go`; or an uploaded local
directory, `flotila deploy -dir`, `server/uploads.go`; `source.upload`: no repository, built only from uploads; `flotila init` detects the stack and a database, writes flotila.yaml, creates project/db/app, `cmd/flotila/init.go`) and
databases (postgres with one optional extension: pgvector, PostGIS or TimescaleDB, `app.ExtensionImages`, mysql, mariadb, mongodb, libsql,
redis, valkey (redis's code paths via `app.RedisLike`, binaries from
`app.RedisCLI`/`RedisServer`, `REDIS_URL`), clickhouse (HTTP; the native
protocol as the Consul service `<id>--native`, links' `CLICKHOUSE_NATIVE_URL`,
parts `native_*` via `app.KindParts`/`PartService`, `flotila proxy -native`)
on dynamic host volumes, restic backups, restore and clone (retention daily/weekly/monthly, `backup.copy`
into the cluster's second repository, `server/backupcopy.go`);
services on the same model: s3 object storage via Garage with a setup task
(backed up with rclone) and a storage browser (buckets, folders, upload, download,
delete through the control plane with the service's key, `internal/s3client`,
`server/s3browser.go`), meilisearch and nats with JetStream (no backups,
`app.Kinds` `NoBackup`), rabbitmq (`-management` tags, user `app` and a vhost
named like the service, port `management` as the Consul service
`<id>--management`, `RABBITMQ_URL` + `RABBITMQ_MANAGEMENT_URL`, backups of
the vhost's definitions through the management API in the curl image,
insights of queues through exec with wget, `flotila proxy -management`;
`server/rabbitinsights.go`, `RabbitInsights.svelte`), link companions in
`app.DBLink.Companions`;
ClickHouse and s3 backups are directories, `render/clickhouse_*.sh`;
postgres replicas: members as task groups on their own volumes, the
primary named in the database's variable, promote and resync, links with
`replica` to the read-only service `<id>--ro`, `render/ha.go`,
`render/pg_ha_*.sh`, `server/dbha.go`, replication tested with
`FLOTILA_IT_IFACE=docker0`; mysql and mariadb replicas on the same model
with GTID replication and a dump as the copy, `render/my_ha_*.sh`; one address per
database of `app.StableKinds`, with or without replicas (#972: links use `<id>.service.consul` and the fixed
`MemberPort` when every node has meta `flotila_dns`, `DBLink.Port` filled by
`setLinkPorts` before each render, containers get `dns_servers` + short TCP
timeouts; `app/stableaddr.go`, `render/stableaddr.go`,
`server/stableaddr.go`); mongodb
replica sets (`replicas` 0 or 2, no `failover`: MongoDB elects): members on
fixed ports `Database.MemberPort`+i (11000-11999, their addresses are in the
set's configuration), key file from the password's hash, roles by a raw
`hello` over /dev/tcp, a loop initiating, growing and shrinking the set and
recording the elected primary, `render/mongo_ha_*.sh`, `server/mongoha.go`;
postgres connection pooler: PgBouncer as
the task group `pool`, links with `pooled` to `<id>--pool`,
`render/pooler.go`; opt-in automatic failover when Nomad marks
the primary's node down, fenced by `disconnect.stop_on_client_after`,
`server/dbfailover.go`; postgres
point-in-time recovery: WAL stream job, base backups, restore into a new
database, switching apps over; `render/pitr.go`, `server/pitr.go`;
postgres query insights (pg_stat_statements preloaded with
`Database.Insights`, tables, unused indexes, connections with cancel and
terminate, read by psql through exec, `server/insights.go`);
redis insights (the same routes: INFO memory/hit rate/evictions/persistence,
key space, clients with kill, slow log via `redis-cli --json`, a sampled
biggest-keys scan `GET /api/addons/{id}/insights/keys` with a Lua batch of
`SCAN` + `MEMORY USAGE` under a 2 s budget; a database's `redis`
`maxmemory`/`maxmemory_policy` on the command line; `app/redis.go`,
`server/redisinsights.go`, `RedisInsights.svelte`; a key browser:
`GET /api/addons/{id}/insights/keys/browse` pages of a `SCAN` pattern with
type/TTL/memory under the same 2 s budget, `GET .../insights/key` a
preview (50 items, 1 KiB strings), `POST .../insights/key` expire/persist/
delete for the project's admin, audited; keys hex-encoded to and from the
Lua scripts (`key_hex`, binary-safe); `server/rediskeys.go`,
`RedisKeys.svelte`);
postgres maintenance (dead rows, (auto)vacuum/analyze times, estimated
table/btree bloat from `pg_stats`, XID age; `GET/POST /api/addons/{id}/maintenance`:
VACUUM (ANALYZE)/ANALYZE/REINDEX CONCURRENTLY by the project's admin in the
background through exec, one per database, leased runs in
`flotila/db-maintenance/<db>`; a database's `maintenance.schedule` cron
for the whole database, `db_maintenance_failed`; the loop measures the XID
age for the `db_wraparound` alert and health check; `app/pgmaint.go`,
`server/pgmaint.go`, `store/dbmaint.go`, `PgMaintenance.svelte`);
mysql/mariadb insights (the same routes: performance_schema statement
digests, tables, unused indexes from index usage, redundant indexes worked
out from `information_schema.STATISTICS`, PROCESSLIST with KILL QUERY or
CONNECTION, one `mysql -N -B` exec with section markers; `Insights` = MySQL
`--performance-schema=OFF` when false, MariaDB `=ON` when true,
`Database.MyArgs`; `server/myinsights.go`, `MySQLInsights.svelte`);
mongodb insights (the same routes: serverStatus, WiredTiger cache,
collections with `$collStats`/`$indexStats` sizes and uses, client
`$currentOp` operations killed with `killOp`, slow operations from each
database's `system.profile`; a database's `profile.slowms` puts
`--profile=1 --slowms=N` on mongod's command line, `Database.MongoArgs`;
one mongosh script printing EJSON after a marker, the password from its
env; `app/mongo.go`, `server/mongoinsights.go`, `MongoInsights.svelte`);
SQL console (`POST /api/addons/{id}/query`: postgres, mysql, mariadb, redis
in the primary through exec, read-only as role `flotila_console` or redis
read commands, writes for the project's admin, text in the audit log;
`server/sqlconsole.go`; `explain` plan/analyze: postgres JSON plans,
MySQL/MariaDB `FORMAT=JSON`, MariaDB `ANALYZE`, one statement, analyze
between BEGIN and ROLLBACK and a write only with `write`, normalized into
one tree with self/share, hot nodes and hints, raw JSON kept;
`server/sqlexplain.go`, `server/sqlplan.go`, `ExplainPlan.svelte`,
`flotila addon query -explain`, MCP `addon_explain`);
schema browser (`GET /api/addons/{id}/schema`: schemas and a page of tables
with row estimates and sizes, `schema`/`q`/`limit`/`offset`, partitions
folded in; `GET .../schema/table`: columns, indexes, foreign keys both
ways, checks, a view's definition; postgres, mysql, mariadb, one catalog
exec as the superuser, names only as checked literals; Schema tab,
`flotila addon schema`, MCP `addon_schema`; `server/dbschema.go`,
`SchemaBrowser.svelte`; the console and the schema browser take `database`, one
inside the add-on, `inDatabase` in `server/innerdbs.go`, `DatabasePicker.svelte`);
temporary database credentials (`POST /api/addons/{id}/temp-credentials`: a user
`tmp_<who>_<hex>` readonly or readwrite for 15 min-1 day, password once, dropped with its
sessions by a loop under a lease or on revoke, access policy `credentials` needs an
elevation, `database` one inside the add-on, `flotila addon connect`; `server/tempcreds.go`, `store/tempcreds.go`);
password rotation per database (`rotate`: postgres, mysql, mariadb,
redis; new password set through exec, stored in the db, backup and link
variables, apps restarted, mysql/redis keep the old one for a grace
period; db.env template noop while on; `app/rotation.go`,
`server/rotation.go`, `store/rotations.go`);
users per app: a link's `role` (owner/readwrite/readonly, postgres,
mysql, mariadb) gives the app its own user `app.LinkUser`, password in
`flotila/db-users/<db>` and the link variable item `user--<db>`, created,
granted and dropped through exec on every save, rotated with the
database; `app/linkuser.go`, `server/dbusers.go`;
databases inside an add-on (#1024: a link's `database`, postgres, mysql,
mariadb: made on the app's save with its own user (role `owner` by default),
closed to the others (Postgres `CONNECT` revoked from PUBLIC), never dropped
but by `DELETE /api/addons/{id}/databases/{database}` (admin, unlinked);
nothing stored, the server is the record; backups dump each into
`db--<name>.<ext>` of the one snapshot, restores/drills/upgrades/clones load
all, masked copies, table restores, imports, console, insights and references
the main one only; `flotila/db-resync/<db>` re-applies users after a restore;
`flotila addon dump -database`, Databases inside card, Terraform
`database`; `app/linkdb.go`, `render/innerdb.go`, `server/innerdbs.go`,
`InnerDatabases.svelte`, docs/guide/database-users.md#a-database-per-app);
users made by hand per database (`POST /api/addons/{id}/users` by the
project's admin: name, role, postgres `schema`, `rotate_with_addon`;
password once on create/rotate, stored with a `_manual_<user>` record
next to the link users and granted by the same sync, delete ends its
sessions; `db_user` events; Database users card, `flotila addon users`,
Terraform `flotila_addon_user`; `app/dbuser.go`,
`server/dbusersmanual.go`);
data masking per database (`masking` rules: null, fixed, email, hash,
name, phone, truncate; run in copies after the restore by the preview
data loop, status `masking`, dry-run check, clones with `mask`;
`app/masking.go`, `server/masking.go`, docs/guide/databases.md);
restore drills per database: latest backup into a throwaway database,
a check, results recorded and notified; `render/drill.go`,
`server/drills.go`); dumps per database (live or from a backup, a batch
job keeps the file an hour, a 15-minute download link `/dl/dump/<token>`,
`flotila addon dump`; `render/dump.go`, `server/dumps.go`; masked by default
for a database with `masking` rules: loaded into a throwaway database in the
dump job, rules run, re-dumped; unmasked needs the project's admin,
`maskTasks`, `dumpMasked`);
major version upgrades of postgres, mysql and mariadb (a new database
with the target version filled by a copy job in its image, pre-upgrade
backup, row counts per table checked, apps switched; the old one stays;
in-place major changes refused; `render/upgrade.go`,
`server/dbupgrade.go`, `flotila addon upgrade`);
backups of service volumes (`backup.kind: volumes`, a restic group per
service on its node, restore stops the service via `App.Restoring`;
`render/volumebackup.go`, `server/volumebackup.go`);
multi-service apps (web with domains, workers; `start_timeout` per
service, a first deploy gets at least 10 min, `render.startTimeout`); PATCH;
PR previews (GitHub/GitLab; `previews.data` per database: the
source's latest backup restored or a seed run of the preview's app, a
loop under a lease, `server/previewdata.go`; branch previews: pushes to
branches matching `previews.branches` globs copy `from` to `br-<slug>`
(`-<hash>` on collision), rebuilt on push with watch paths, removed when
the branch is deleted, `max_branches` default 5, branch per environment in
`flotila/branch-previews/<project>` and `branch_previews` on the project
list; `app/branchpreview.go`, `server/branchpreviews.go`,
`store/branchpreviews.go`); environment copy (with a
`ttl`: ephemeral, removed by a loop under a lease when it expires, PATCH
moves the expiry, `data` fills like previews, `flotila env create|extend|keep|delete`, data mode `volumes`: an app's
volume backups restored into the copy while its services are held,
`App.Filling`, `server/volumedata.go`,
`server/ephemeral.go`, `store/ephemeral.go`; services without a domain
drop what needs one, `dropped` per app, `server.copyServices`); users with roles
viewer/deployer/admin, project limits, API tokens, audit log; terminal
(websocket exec); logs and metrics; notifications (slack, discord, telegram,
webhook, Teams, email over SMTP, ntfy, PagerDuty with incidents that
resolve, Mattermost, Google Chat, Gotify (http only on a private
address), Pushover (emergency for critical alerts, cancelled by tag when
they clear), Matrix (client-server API `PUT` with a bot's access token,
HTML `formatted_body`, `m.notice` for info, txnId hashed from the event),
Opsgenie (Alert API, `region` us/eu, alias per alert condition closed on
resolve, P1-P5 from the severity, info created and closed at once; no
digests); `server/notifykinds.go`); labels + batched rollouts with rollback and pre-change backups;
image watches (notify or rollout on new tags, policy patch/minor/major);
templates (Ghost, WordPress, n8n, Plausible, Umami, Uptime Kuma, Metabase,
Gitea, listmonk, Outline, Directus, Grafana, Vaultwarden, Nextcloud,
Mattermost, PocketBase, Forgejo, Paperless-ngx, NocoDB, Baserow, Docmost,
Immich (pgvector database, machine learning as an optional app: a param's `options`, `when` on apps/databases and `{when, value, else}` env values), Actual Budget, custom; `internal/templates/builtin/`,
brand hues of the gallery's monograms in `web/src/lib/templates.svelte.js`,
pinned tags, every one validated like a PUT in `TestBuiltinValid`) and
template registries (index.json at a URL or a GitHub repository at a ref,
sha256 per file, optional ed25519 signature, cached in
`flotila/template-cache/`, optional unsigned `site/stats.json` + `site/logos/<name>.webp`
shown as `upstream` (`flotila/template-upstream/<registry>`, logos through
`GET /api/template-logos/{registry}/{template}` from memory,
`templates/upstream.go`, `server/templatelogos.go`), refs `registry:name`, a registry template
replaces a built-in one of the same name; `templates/registry.go`,
`server/templateregistries.go`, `flotila templates index|keygen`; `#/templates?deploy=<ref>` opens Use… for a template, linked from the official registry's website pipozzz.github.io/flotila-templates); `flotila.yaml`
export/plan/apply (GitOps: a project follows the file in a repository
of a GitHub/GitLab/Gitea connection or a URL, planned on push and every
interval, applied in mode apply as `gitops:<project>`, drift reported,
`self_heal`; `flotila/gitops/<project>`, `server/gitops.go`,
`flotila gitops`, Terraform `flotila_gitops`, docs/guide/gitops.md; plans on
pull/merge requests to the followed branch that change the file: one
comment per request and project found by the marker
`<!-- flotila:gitops-plan:<project> -->` and updated on each push
(`UpsertComment` in `internal/github` and `internal/gitforge`), commit
status `flotila/plan/<project>`, open requests in the record's `prs`
(`pull_requests` in GET), forks skipped, `pr_comments: false` turns it
off; `server/gitopsprs.go`); developer CLI (`flotila login`, `logs -f`, `exec`, `proxy` (a local
port tunnelled over a websocket per connection to a database or service,
`server/proxy.go`, `cmd/flotila/proxy.go`),
`env set`, `deploy -wait`, `rollback`, `release`; docs/guide/cli.md); Terraform provider (released for the Registry by
`terraform-provider.yml` on `terraform-provider/v*` tags: mirror repo
`pipozzz/terraform-provider-flotila`, GoReleaser, docs from `go generate`); schema versions + migrations +
read-only mode + backup restore for safe control-plane upgrades;
`deploy/bootstrap.sh` builds a whole cluster on bare Linux machines;
sign-in with 2FA (TOTP, recovery codes), passkeys (WebAuthn on the
stdlib, `internal/webauthn` with the software authenticator `softauth`,
`server/passkeys.go`; passwordless or in place of the code), active
sessions with revocation (records in `flotila/sessions/<user>`,
`server/sessions.go`) and SSO (OpenID Connect, GitHub,
SAML 2.0 via gosaml2 with the fake IdP `internal/samltest`, `server/saml.go`);
SCIM 2.0 provisioning per provider (users with `disabled`, groups as teams
owned by the IdP; `server/scim.go`);
SSO group mappings (a provider's `group_mappings`: an OIDC `groups`/SAML
groups value or GitHub org → a team and/or a project role, synced at every
sign-in; what a provider gave is kept per provider in the user's
`sso_groups` (last groups, teams it added, its project roles counted by
`identityFor`/`topRole` apart from `bindings`), only that is taken back;
mapping changes, provider removal and unlinking re-sync from the last
groups; a failed sync refuses the sign-in; `sso_groups_synced` events,
`groups`/`synced` in the sign-in history, `GET
/api/sso/providers/{name}/groups` for the form's preview;
`server/ssogroups.go`, `SsoGroupMappings.svelte`, docs/guide/sign-in.md);
cron jobs per app (periodic jobs with the app's image, env and links);
release command per app (runs once per new image before the deploy,
`server/release.go`, `render/release.go`; rollouts wait for it);
one-off runs (`flotila run`, Runs tab: a command in the app's image with
its env, output and exit code, interactive through exec; `server/runs.go`,
`render/run.go`);
env groups per project or environment and `${{app.KEY}}` / `${{db.URL}}`
references, resolved before each deploy into the service's link variable
(`_env`), dependents redeployed by a rollout; service addresses
`${{api.HOSTPORT}}`/`HOST`/`PORT`/`INTERNAL_URL` (`${{api.worker.…}}` a
named service) rendered on the node from Consul, also inside a longer
value: segments in the item `_addrs`, template `secrets/addrs.env`
(`render/addrs.go`), in config files as `FileDBRef.Addr`, compose/Render
imports map service URLs to them; the forms' Insert reference picker and
checks from `GET /api/projects/{p}/references` (names only, `server/references.go`,
`lib/refs.js`, `RefPicker.svelte`, `RefWarn.svelte`) (`server/envgroups.go`,
`app/envgroup.go`, docs/guide/env.md; also in `flotila.yaml`,
`flotila env -g` and Terraform `flotila_env_group`);
external secrets (`${{secret:store:path#key}}` from Vault, 1Password
Connect or Infisical stores per project, fetched by the resolver, refresh
loop redeploys on change; `internal/secretstore` with the fake
`storetest`, `server/secretstores.go`);
private registry credentials per host (copied to each task's own variable path);
docker-compose import (`flotila import compose`, `POST /api/import/compose`)
into a `flotila.yaml`; `docker run` import (#682: `internal/dockerrun`
splits the command like a shell and writes a one-service compose document
that `compose.ConvertFiles` converts, host-level flags dropped with
warnings; `POST /api/import/docker-run`, `flotila import docker-run`, the
import page's docker run tab, docs/guide/as-code.md#from-a-docker-run-command); release workflow (GHCR images, binaries on `v*` tags);
placement per service and database (a service's `placement`: Nomad node
pool required or preferred, spread over nodes or a meta key; one pool =
the job's own, a mix = `all` with `${node.pool}` constraints; volumes on
the roomiest node of the pool; `app/placement.go`, `render/placement.go`,
`server/placement.go`, docs/guide/placement.md);
cluster autoscaling groups (Hetzner Cloud servers or DigitalOcean droplets
joining via bootstrap.sh, `internal/autoscale`, `server/autoscaling.go`) in
cloud accounts (project/team tokens of provider `hetzner`/`digitalocean`
whose options the group form lists, `server/clouds.go`; a group's
`digitalocean` template: sizes, region, image, VPC, tags, SSH keys; droplets
tagged `flotila-autoscaling` + `flotila-group:<group>` and named
`<group>-…`, deleted only after a re-read shows both, `autoscale/digitalocean.go`,
`DigitalOceanServers.svelte`); tested
with fake APIs (`internal/autoscale/hcloudtest`, `internal/autoscale/dotest`,
`test/bootstrap/autoscale.sh` for both; join tokens: an ES256 JWT per
new server (30 min) or Add node command (24 h) signed with `jwt_key` of
`flotila/cluster/join`, logged in by bootstrap.sh through the Nomad JWT
auth method `flotila-join` as a 10-minute `flotila-join-client` token;
the old non-expiring token used only while no key is stored, revoked by
bootstrap.sh's `autoscale_join`, `legacy_token` on the join command;
`server/jointoken.go`); app autoscaling (a service's
`autoscale`: Nomad Autoscaler + a small Prometheus in job
`flotila-autoscaler`, CPU/memory/requests per second from the edge,
`render/scaling.go`, `server/appscaling.go`; deploys keep its counts);
central logs (VictoriaLogs + Vector collector,
`deploy/jobs/logs.nomad.hcl`, `log-collector.nomad.hcl`, search and tail
with project scoping, `server/logsearch.go`); tracing (VictoriaTraces +
an OpenTelemetry Collector per node on the Docker bridge, opt-in
components; deploys set `OTEL_*` env while the collector runs,
`render.OTelEnv`; trace search and waterfall with project scoping, log
lines link by `trace_id`; `server/traces.go`, docs/guide/tracing.md); log drains per project (Loki, Datadog, Better Stack, syslog, HTTP as
sinks of the log collector, config in the collector's variable `nomad/jobs/flotila-log-collector`,
status from the collectors' counters in central logs, `render/logdrains.go`,
`server/logdrains.go`, docs/guide/log-drains.md); metrics history (charts over 1h-15d per app,
database and node from the autoscaler's Prometheus, `server/history.go`;
right-sizing: reservations against 7/14 days of use, suggestions and
Apply per service, `app/rightsize.go`, `server/rightsizing.go`,
docs/guide/rightsizing.md#automatic-sizes: a service's `auto_size` bounds
(memory and/or CPU): `app.NextSize` raises by half on an OOM kill of the
running job version, else at most daily from `Rightsize`, lowers by at most
half with 72 h of metrics, undoes a lowered size on an OOM within a week or a
failed deploy and holds 14 days; a loop every minute under a lease sends a
PATCH as `autosize:<project>` (project admin: no approval, freezes checked
first), last change in `flotila/auto-size/<app>` written before the PATCH;
files keep a size within the bounds (`KeepAutoSize`), `app_resized`;
`app/autosize.go`, `server/autosize.go`); service level objectives (a web
service's `slo`: availability and latency at the edge over 7d/28d, error
budget, multi-window burn alerts `slo_fast_burn`/`slo_slow_burn`,
`app/slo.go`, `server/slo.go`, docs/guide/slo.md); traffic analytics (an
app's requests, status classes, latency, top paths, referrers, user agents,
client IPs for admins, and per app of a project, from the edge's access log
in central logs through LogsQL `unpack_json` + `stats`; the edge variable's
`ACCESS_LOG`; `server/traffic.go`, docs/guide/traffic.md); service map per project and environment (routes, links, env
references and traced client spans as a graph, `server/servicemap.go`,
docs/guide/service-map.md); cost estimates (cluster prices per vCPU-GHz,
GB memory and GB volume or from a server's price in `flotila/pricing`,
reserved and used cost per project, environment and app, right-sizing
savings; `app/pricing.go`, `server/costs.go`, docs/guide/costs.md; a
project's `budget`: monthly amounts against the forecast, thresholds as
`budget` alerts, `app/budget.go`, `server/budgets.go`; monthly cost
reports: hourly samples summed per month in
`flotila/cost-reports/<project>/<YYYY-MM>` under a lease, final on the
1st, 24 months, JSON/CSV per month for project admins, the running month
on demand, sent with the CSV attached through the digest's channels with
`digest.cost_report`; `server/costreports.go`, `store/costreports.go`);
project digests (a project's `digest`: weekly/daily at an hour in a time
zone to channels, deploys, builds, alerts, incidents, uptime, SLOs, cost,
vulnerabilities, what expires, approvals; HTML email, text chat; preview
and send now; `app/digest.go`, `server/digest.go`, `store/digest.go`);
DORA metrics per project (deploy frequency, lead time, change failure
rate, time to restore from the event log; builds print the commit time,
kept per build in `flotila/dora/<app>`, job meta `flotila.build`, the
first healthy deploy's `lead_s`; `server/dora.go`, docs/guide/dora.md);
edge access rules per service (`redirect_from`, `allow_ips`, `basic_auth`
with bcrypt hashes; Consul meta/tags read by the edge template,
`app/edge.go`; `rate_limit` per client IP with caddy-ratelimit, 429 counts
on the Edge page, `app/ratelimit.go`; `waf` detect/block with the OWASP
CRS through coraza-caddy, paranoia and excluded rules, matches read from
the edge's log on the Edge page, `app/waf.go`, `server/waf.go`;
`sign_in`: flotila users of the project (teams/users lists) through
Caddy `forward_auth` to `/_flotila/auth/check`, a code from flotila's
domain traded for a per-domain HMAC cookie, `X-Flotila-User` to the app,
`app/signin.go`, `server/edgeauth.go`); maintenance mode and error pages per service (meta
`flotila_maint`, `flotila_page_<code>`, `flotila maintenance on|off`) and
the edge's unknown app page (`server/edgepages.go`); uptime checks (HTTP/TCP
from the control plane under one lease, 90 days of results, `check_down`
alert; `server/uptime.go`; heartbeat checks pinged at `/ping/<token>[/start|/fail]`, missed after interval + grace, `server/heartbeats.go`; a check's `locations`: `control-plane`, `edge`, `edge:<node>`, run by the edge job's `probe` group (curl in a shell loop, token in `nomad/jobs/flotila-edge/probe`, `/_flotila/probe/checks|results`), results per location in `flotila/uptime/edge/<check>/<node>`, `down_when` any/majority/all, `server/edgechecks.go`) and public status pages with incidents, scheduled maintenance (checks paused in a window) and
subscribers (email double opt-in through an email channel, signed webhooks; an outbox sent by a
loop under a lease, `server/statussubs.go`, `store/statussubs.go`) and an
own domain through the edge (`STATUS_DOMAINS`, `server/statuspages.go`,
docs/guide/uptime.md) and branding (logo and favicon uploaded into
`flotila/uptime/page-assets/<page>/<kind>` or by https URL, served at
`/status/<page>/logo`, accent, theme, header links, footer; no HTML or
scripts, `server/statusbrand.go`) and feeds (`feed.atom`/`feed.rss` of
incidents and maintenance with `tag:` ids, `status.json` `version: 1`, a
script-free `/embed` widget framed only by the page's `embed_origins`,
`badge.svg`; `server/statusfeeds.go`) and private pages (`access`
password: a bcrypt hash in `flotila/uptime/page-access/<page>`, a form,
throttled, a signed cookie; `sign_in`: the project's users, the session on
`/status/<page>`, the edge's code dance on its own domain; feeds, JSON,
widget by a rotatable `?token=`, badges `private`, responses `private,
no-store` + `noindex`; `server/statusaccess.go`); TLS certificates of https checks
(verified in `VerifyConnection` against the requested host, a failing one
down with the reason unless `ignore_tls`, the latest leaf on the check's
state as `cert`, `cert_expiry_days` default 14 raising `cert_expiring`
once per fingerprint, in the `certificates` health check; edge probes
only verify, type `http-insecure`; `server/uptimecerts.go`; DNS checks: type `dns`, the target's
A/AAAA/CNAME/MX/TXT/NS record through the system's or a `dns.resolver`
(`net.Resolver`, injectable `dnsLookup`), `values` any/all, the answer in
the reason; JSON assertions of http checks: `json` up to 5 path +
equals/not_equals/exists; both control plane only, edge locations refused;
`server/uptimedns.go`, `server/uptimejson.go`; multi-step checks: type
`http-steps`, up to 10 `steps` (method, URL, headers, body, expect/keyword/json
per step through the shared `doHTTP`) with one cookie jar, `captures` (json
path or header) as `{{name}}` in later steps only, the result names the failing
step, secret headers/`body_secret` write-only and kept by position on PUT,
control plane only, `server/uptimesteps.go`, `CheckSteps.svelte`); MCP endpoint for AI agents (`POST /api/mcp`, tools that call the API
with the caller's token, `server/mcp.go`, docs/guide/mcp.md); event log (deploys, builds, rollouts, alerts and
API writes as `audit`, `GET /api/events` with a cursor, Events page;
hash chain `prev`/`hash` per event, `GET /api/events/verify` and
`/export` as JSON lines) and
signed outgoing webhooks per project with retries (`server/events.go`,
`store/events.go`, docs/guide/events.md); alerts (node_down, service_down, crash_loop,
memory_high, disk_high, error_rate, latency_high, check_down: conditions with
pending/firing state in the notify variable, `server/alerts.go`; rules
with thresholds, scope and channels, silences and history,
`server/alertrules.go`; `log_match` rules count lines in central logs per
rule, `server/logalerts.go`; on-call: schedules with layers and overrides,
escalation policies per project, user contact methods, incidents opened by
a rule's `escalation`, escalated under a lease, acknowledged in the UI or
through `/ack/{token}`; `server/oncall.go`, `server/oncall_api.go`,
`store/oncall.go`, docs/guide/notifications.md; calendar export:
`GET /api/oncall/schedules/{id}/calendar.ics` (past 7 + next 90 days,
RFC 5545 on the stdlib) and a user's secret feed `/oncall/ical/<token>.ics`
of own shifts in the projects they see, one per user by its hash in
`flotila/oncall/feeds/`, `GET/POST/DELETE /api/me/oncall/calendar`;
`server/oncallical.go`, `store/oncallfeeds.go`, `OncallCalendar.svelte`; inbound alerts:
endpoints per project at `/hooks/alerts/<token>` (Alertmanager, Grafana,
generic JSON) open, update and resolve incidents that page the endpoint's
policy, dedup by fingerprint with a CAS record, 202 then paged in the
background, last payloads kept; `server/inboundalerts.go`,
`store/inboundalerts.go`; incident timelines: typed `log` entries (opened, page with
target/method/result, escalated, update, ack, resolved, note, postmortem) capped at 200
entries/32 KiB keeping the first, notes `POST /api/oncall/incidents/{id}/notes`, filters
and pages on the list, MTTA/MTTR `GET /api/oncall/incidents/stats` (also in digests),
resolved ones kept 90 days or while a postmortem exists; postmortems in
`flotila/postmortems/<incident>` (Markdown rendered without HTML, action items,
draft/published, admins write), published as plain text to a status page incident of the
project (rewrites its own update); `server/incidents.go`, `server/postmortems.go`,
`store/postmortems.go`, Incidents and Incident pages, `web/src/lib/markdown.js`); edge client IP behind a CDN
(`TRUSTED_PROXIES`); custom domain verification (TXT `_flotila-challenge.<domain>` per
project claim, wildcards proven at the apex, most specific claim owns a
name, checked in putApp/putProject, in-use names grandfathered, free
suffixes; `app/domains.go`, `server/domains.go`, docs/guide/domains.md); TCP services at the edge (a service's
`tcp_port`, caddy-l4 `layer4` block, ports 10000-10999, `server/tcp.go`);
disaster recovery (`bootstrap.sh --restore`, drill
in `test/bootstrap/dr.sh`, docs/guide/disaster-recovery.md); edge DNS
(A records of the healthy edge nodes at Cloudflare, Route 53, Hetzner
or DigitalOcean, node meta `flotila_public_ip` from
`bootstrap.sh --public-ip`, `internal/edgedns` with the fakes `cftest`
and `dnstest`, `server/edgedns.go`); Edge page (nodes, certificates checked with a TLS
handshake per domain plus Caddy's certificate errors from its log, routes
from the app records, settings, Edge DNS, unknown app page and CrowdSec in
one place; `server/edge.go`); GitHub App connections (manifest flow,
repository and branch pickers, short-lived per-repository build tokens,
one webhook per connection for pushes and PR previews, commit statuses, GitHub deployments per build (in_progress/success/failure, previews transient and inactive on close, `githubDeploy`),
preview comments; `internal/github` with the fake `ghtest`,
`server/github.go`, docs/guide/github.md); GitLab and Gitea/Forgejo
connections (access token per instance, repository webhook added when an
app is saved, pushes, merge/pull request previews, commit statuses;
`internal/gitforge` with the fake `forgetest`, `server/gitconns.go`,
docs/guide/gitlab.md); Components page (flotila's own jobs: health,
version, nodes, what needs them, remove, install and settings from the
embedded `deploy/jobs` files with a plan preview; `server/components.go`,
`server/components_install.go`, `deploy/embed.go`; updates when this
release's file runs other images, `server/components_update.go`; the build registry is
zot, its domain, S3/R2 storage and generated logins set there,
`server/registry_managed.go`, `internal/s3check`; `backup_bucket`: images under `zot/` in the
backup repository's bucket with its keys, kept in step, `server/registry_bucket.go`); image scanning (Trivy batch jobs in flotila-system
over the apps' images, results per image, `vulnerabilities_found` event,
deploy policy `block_severity`; SBOMs from the same run (packages per image,
CycloneDX download, package search across apps, `server/sbom.go`); `render/scan.go`, `server/scans.go`,
`store/scans.go`, Security page and app tab, docs/guide/scanning.md);
image signatures (a project's `signatures`: cosign key pairs verified in
putApp and a build's deploy, images pinned to the verified digest
`App.ImageRef`, flotila signs its builds with a project key;
`internal/cosign`, `registry/oci.go` with the fake `registry/regtest`,
`server/signatures.go`, docs/guide/signatures.md; keyless Sigstore
identities: TUF trust root, Fulcio and Rekor checks on the stdlib,
`internal/sigstore`, `server/sigstore.go`; SLSA v1 provenance of every git
build (#749): an in-toto statement (repository, ref, commit, builder + its
input's sha256 printed as `render.BuildInputMark`, build arg/secret names
only, platforms, BuildKit attestation manifests) attached by the reconciler
before the deploy as a cosign attestation (`.att`, DSSE, `cosign.Attest`),
signed with the project key when `sign_builds`, a record per build in
`flotila/provenance/<app>`; `signatures.require_provenance` verifies it in
`verifyImage`; `GET /api/apps/{id}/builds/{build}/provenance`, Builds tab
dialog, checklist `image_provenance`; `internal/provenance`,
`cosign/attest.go`, `server/provenance.go`, `BuildProvenance.svelte`); platform health checks (Raft, versions, nodes, disk, clocks, edge,
certificates, backups, drills, components, registry, token, admins' 2FA,
schema; `GET /api/health/checks`, `flotila doctor`, hourly run with
`health_check_failed`, `server/health.go`, Health card on the Cluster
page); cluster page (client nodes made in a cloud account: `POST
/api/cluster/nodes`, records `flotila/cluster/machines/<node>`, the node's
removal deletes the server, `server/cloudnodes.go`, `store/machines.go`,
`CloudMachine.svelte`, `flotila nodes add|remove`; nodes, Raft servers, drain,
eligibility, join command for client nodes, removing down nodes;
`server/cluster.go`, `test/bootstrap/cluster.sh`); CrowdSec at the edge (Local API job and
agents on the edge nodes reading the edge's access log from Docker, bouncer
in the edge image, decisions with unblock and manual bans, community
blocklist and console enrollment; `allow`: addresses never blocked, the item
`allow` of `nomad/jobs/flotila-crowdsec/lapi` rendered as a file that a loop in
the LAPI task keeps CrowdSec's allowlist `flotila` to; `server/crowdsec.go`,
`internal/crowdsec`, `render/crowdsec.go`); rolling upgrades of
Nomad/Consul and flotila node by node through a node agent bootstrap.sh
installs (`flotila-agent`, `server/upgrades.go`, `test/bootstrap/upgrade.sh`);
project quotas (CPU, memory, apps, databases, volumes; checked on every
app/database save, usage per environment with running CPU/memory from
the metrics; `app/quota.go`, `server/quotas.go`; `volume_gb` against the
last volume measurement: new volumes refused at it, `quota_exceeded`
alert, in `flotila.yaml` and Terraform `flotila_project`); roles per project
(bindings on users and teams raise the account role in one project,
`need()` checks the role in the request's project, `identity.sees`
also checks the route's role, `needAny` for deployer routes with the
project in the body; teams in `flotila/teams`, `server/teams.go`;
just-in-time access: a project's `access` policy, requests in
`flotila/access` added by `identityFor` while in force, approvers by
role without elevations, break glass; `server/access.go`,
`store/access.go`, `flotila access`, docs/guide/access.md);
terminal recording (every exec session as asciicast into the central logs,
namespace `flotila-recordings`, `terminal_session` events as the index,
admin playback on the Security page, retention in `flotila/recordings`,
a project's `terminal.require_recording` refuses with 412;
`server/recordings.go`, docs/guide/terminal-recording.md; #747
`terminal.require_reason` (428 `reason_required`) and, in protected
environments, `require_approval` (403 `approval_required`) for exec, file
copy, proxy and console writes via `gateSession`: the reason in
`X-Flotila-Reason`(`-Base64`) or the subprotocol `reason.<base64url>`,
kept in the recording title, events and audit note; grants are access
requests of kind `session` (target, minutes 15-`max_minutes`), never
elevations; `GET /api/{apps,dbs}/{id}/session-access`, CLI `-reason`
waits for approval (`cmd/flotila/session.go`), `SessionGate.svelte`;
`server/sessiongate.go`, `app/terminal.go`)
and API tokens limited to projects and capped by role; canary and blue-green deploys per service
(`deploy.strategy`: Nomad canaries with the `flotila.canary` tag, edge
weights from service meta `flotila_weight` or the edge variable's
`CANARY_WEIGHTS`, header/cookie routing, promote/abort/weight, auto-promote
loop that aborts on a firing alert; `app/deploy.go`, `server/canary.go`,
`flotila canary`, docs/guide/canary.md); deploy verification (a service's
`verify`: HTTP checks on the new instances for a window after the
deployment is healthy, a failure rolls back to the record the previous
deploy deployed, `flotila/verify/<app>` written from `deployApp`;
rollouts wait for it; `app/verify.go`, `server/verify.go`,
docs/guide/verification.md); sleeping idle apps (a
web service's `sleep_after`: scale to 0 without edge requests, the edge's
`SLEEPING` sites wake it through the control plane's `/wake/_domain/`,
previews' default `previews.sleep_after`; `app/sleep.go`,
`server/sleep.go`, docs/guide/sleeping.md); scheduled scaling (a
service's `schedule`: cron entries setting the count or autoscale
bounds, the entry in force stored in `App.Scheduled` and rendered,
`app/schedule.go`, `server/schedule.go`, docs/guide/scheduled-scaling.md); deploy approvals (a
project's `protected` environments: a deployer's writes there are stored
in `flotila/approvals/` and answered 202, approving replays the request
through the same handler as the approver, a stale one (target changed,
spec fingerprint) needs `force`, pushed builds there wait as approvals,
`flotila approvals`, apply lists waiting changes; `server/approvals.go`, `store/approvals.go`,
docs/guide/approvals.md; required approvals: a protected environment's `required` 1-3, votes
`approvals [{user,at}]` added check-and-set per distinct user (never the requester, teams
count per member), the last one replays as that approver, any rejection ends it, stale/force
checked on the last, `approval_partial` events, partly approved ones in the digest); deploy freezes (a project's `freezes`: recurring cron +
duration or from/until windows per environment, 423 for deployers in the
approvals gate, held in protected environments, `?override_freeze=true`
for admins in the audit log, rollout batches and pushed builds wait;
`app/freeze.go`, `server/freeze.go`, docs/guide/freezes.md); guardrail policies (global in
`flotila/policies` and a project's `policies`: registries, no latest,
digest, min instances, verify, max CPU/memory, backups; deny 422 or warn
`warnings` in putApp/putDB, plan shows them, violations list per project;
`app/policy.go`, `server/policies.go`, docs/guide/policies.md); env history (every change of an app's env as a version
with who and which keys, values kept for restore but never returned, in
`flotila/env-history/<id>`, recorded by `store.Put`; restore is PATCH
`env_restore`, `flotila env history|rollback`; `store/envhistory.go`,
`server/envhistory.go`); deploy history (each deploy that makes a job version recorded in
`flotila/deploys/<app>/<seq>` with env values hashed; diffs per setting and
commits between builds through the repository connection's compare API;
Deploys tab, rollback dialog, approvals; `server/deploys.go`,
`store/deploys.go`, docs/guide/concepts.md); deploy failure explanations
(`GET /api/apps/{id}/explain`: placement, image pull, OOM, crash, health
check or deadline from Nomad's evaluations and task events, a hint and the
last log lines; in `deploy_failed` notifications and `deploy -wait`;
`server/explain.go`); keyless CI deploys (CI trust rules per project: issuer, claim
patterns, role, TTL; `POST /api/auth/ci-token` exchanges a GitHub/GitLab
OIDC ID token for a stateless HMAC token `flci_…` checked against its
rule; `FLOTILA_OIDC=true`, `flotila ci-token`, Terraform
`flotila_ci_trust`; `internal/ciauth` with the fake issuer `citest`,
`server/citrust.go`, docs/guide/ci.md); deploy hooks (secret URLs `POST /hooks/deploy/<token>`
per app: an image tag, a git build or a redeploy via `App.Restarted`, run through `need()`/`gate()`
as `hook:<app>/<name>`, stored by the token's hash in `flotila/deploy-hooks/`, `flotila hooks`,
Terraform `flotila_deploy_hook`; `server/deployhooks.go`, `store/deployhooks.go`; registry
webhooks on the same URL: Docker Hub, GitHub package events, Harbor, Quay, generic
`{image,tag}` parsed in `server/registryhooks.go`, repository must be the app's image's
(422), hook `tags` globs (others 200 `ignored`), optional `secret` checked as
`X-Hub-Signature-256` or `Authorization`, `PATCH .../hooks/{name}`, `last_source`;
`flotila hooks create -tags -secret`, Terraform `tags`/`secret`); environment compare and promote (`GET /api/projects/{p}/compare`: apps and databases by name, settings flattened like the deploy diff, env values hashed and never returned, git apps by commit; `POST /api/projects/{p}/promote`: the source's image, optionally `resources` and missing env keys (`keys` empty or `values`), one gated PATCH per app as the caller, `?promote_from=` lets a git app take the image; `flotila env diff`, `flotila promote`, MCP `compare_environments`/`promote`, Compare and promote card on the project page; `server/promote.go`, docs/guide/promote.md);
env matrix (#730: `GET /api/projects/{p}/env-matrix?app=NAME`: one app's keys (own, `<svc>:KEY`, env groups, links) × environments, cells set/empty/missing/no_app/no_service with a value class per row computed on the server, never values; `POST .../env-matrix/copy {app,key,from,to}` reads the source value server-side and sends a gated PATCH per target as the caller (approvals, freezes, `env` scope), out of a protected environment only for the project's admin, group/link keys 422; Env matrix card in project settings `env`, inline on the app page for non-admins, `flotila env matrix [copy]`; `server/envmatrix.go`, `EnvMatrix.svelte`, docs/guide/env.md#env-matrix);
start order (a service's `depends_on`: services of the app with a port and
linked databases by name, `healthy`/`started`, a busybox prestart task
`depends-on` watching their Consul services through templates until the
start timeout, cycles refused, compose `depends_on` mapped, explain kind
`depends_on`; a deploy also waits for linked databases still starting,
`App.WaitLinks` from `server/linkwait.go`; other apps' services (#649):
`{app, service}` (or `service: app.svc`), checked and cycles across
stored apps refused in putApp, `Dependency.Consul` filled before render,
`App.WaitApps` for address references to an app still starting unless it
waits for this one, apply orders them first, clones/templates drop them;
`server/dependsapps.go`; `app/depends.go`,
`render/depends.go`, docs/guide/concepts.md);
volume usage (an hourly batch job `flotila-volume-usage-<time>` under a
lease runs du/df per node over the host volumes' paths bind-mounted
read-only, sizes and 30 daily points per owner in
`flotila/volumes/usage/<id>`, nodes' disks in `flotila/volumes/state`;
app/database Volume sizes cards, project usage, Cluster → Volumes,
costs at measured sizes, `volume_high` alert with `growth`, health check
`volumes`; `render/volumeusage.go`, `server/volumeusage.go`,
`store/volumeusage.go`, docs/guide/volumes.md); status badges
(shields-style SVG at `GET /badge/<token>.svg` without sign-in: an app's deploy state or
version, a check's uptime, a status page's state; per project (admin), stored by the token's
hash in `flotila/badges/`, label and value only, unknown/revoked = grey 404, cached 30 s +
`max-age=60`; Badges card in project settings; `server/badges.go`, `store/badges.go`,
docs/guide/badges.md); apps saved as templates (`POST /api/apps/{id}/template`:
the app and its linked databases as `${name}`/`${name}-<suffix>`, env values as
params (secret-looking keys generated, values only with `include_values` for the
project's admin), domains as required params, `save` stores a custom template
(admin); "Save as template" on the app page, `flotila templates save`;
`templates/fromapp.go`, `server/templates.go`, docs/guide/templates.md); custom app metrics (a
service's `metrics`: port, path, interval; a Consul service `<id>-<svc>-metrics` tagged
`flotila.metrics` with the app in its meta, scraped by the autoscaler's Prometheus as job
`apps` with labels `flotila_app`/`flotila_service`; names, labels, charts and saved charts in
`flotila/metric-charts/<app>` from structured queries with `flotila_app` injected, alert kind
`metric` with `below`; `app/metrics.go`, `render/metrics.go`, `server/appmetrics.go`,
`store/metriccharts.go`, docs/guide/app-metrics.md); sign-in history (password,
passkey and SSO attempts on existing accounts with address, agent summary, method and
result in `flotila/signins/<user>`: 100 entries of 90 days, at most 50 failures, devices
apart; `auth_new_device` for an agent + /24 or /48 not seen in 90 days, mailed to the
user's email contacts or SSO email, `auth_failures` at the fifth failure in 15 min;
`GET /api/me/signins`, `/api/users/{name}/signins`, Account and Users pages;
`server/signins.go`, `store/signins.go`, docs/guide/sign-in.md);
shell completion (`flotila completion bash|zsh|fish`, scripts calling
`flotila __complete`, the table of commands and flags in commands.go checked
against the source by a go/ast test, app/db/project names from the API
cached 60 s in the user's cache dir) and `flotila open` (the app's UI page,
tab or `-site`; `cmd/flotila/completion.go`, `cmd/flotila/open.go`,
docs/guide/cli.md); personal notifications
(`GET/PUT /api/me/notifications`, own only: subscriptions of a project or `*` to events or
`alerts`, `only_mine` for deploys the user started (deploy records' `by`, stamped by putApp),
`via` email/contacts/contact-<n>; quiet hours held in `flotila/notify-held/<user>` and sent as
one summary, on-call alerts bypass them; delivered by the notify loop after the claim with
access checked at delivery; `flotila/notify-prefs/<user>`, `server/notifyprefs.go`,
`store/notifyprefs.go`, Account page, docs/guide/notifications.md); in-app
inbox (#722: a view, no items stored: the event log filtered by the user's
subscriptions or a default (own deploys, decided approvals/access,
scheduled deploys; the log's `user` = whom a notify event concerns, the
event's `subject`/`owner` or the deployer) + own tokens/invites/sign-ins +
what waits (approvals they may give, access to decide, unacknowledged
incidents that paged them); read state `flotila/inbox/<user>` (last event
read, `read_at`, 200 IDs); `GET /api/me/inbox`, `POST /api/me/inbox/read`
(not audited); bell + dialog in the header, `#/inbox`, 30 s poll;
`server/inbox.go`, `store/inbox.go`, `InboxBell.svelte`,
`lib/inbox.svelte.js`, docs/guide/notifications.md#in-app-inbox); config
files per service (a service's `files`: path, content, mode, `secret`;
contents in `flotila/files/<app>/<svc>`, the record keeps hashes, secret
content never returned, a PUT without it keeps it; references resolved
into the link variable item `_file_<hash>`, a template per file bound
read-only at the path, `${{db.URL}}` split into segments rendered on the
node, meta `flotila.files`; export, plan, deploy diff by hash, Terraform
`files`, UI service form; `app/files.go`, `store/files.go`,
`render/files.go`, `server/files.go`, docs/guide/config-files.md); API token
expiry (`expires_in`/`expires_at` at creation, 401 after it, a cluster maximum
lifetime in `flotila/token-policy` for new tokens only, `last_used` written
check-and-set at most hourly, `token_expiring` 7d/1d and `token_expired` from
the notify loop to the owner and channels, unused tokens report
`GET /api/tokens/unused` with revoke on the Users page, `flotila tokens`;
`server/tokens.go`, `TokenPolicy.svelte`, docs/guide/sign-in.md); health
check types (a service's `health`: http with path/headers/host, tcp, grpc,
command (a script check in the app task; a worker gets a portless Consul
service without the edge tag), interval/timeout, `failures` + `grace` as
`check_restart`; `health_path` folded into `health.path` and mirrored back,
an app with only `health_path` renders the same job; explain's `check`,
compose `healthcheck` mapped, Terraform `services.health`; `app/health.go`,
`render/health.go`, `compose/health.go`, docs/guide/concepts.md); user invitations
(`POST /api/invites`: role, projects, bindings, teams, email, expiry 1h-30d, `require_2fa`,
never above the inviter's roles; single-use link `/invite/<token>` → `#/invite/<token>`,
token kept by its sha256 in `flotila/invites/`, mailed through the first email channel;
accept with username + password (+ TOTP from a signed setup) by a CAS delete, or with SSO
via `?invite=` in the signed sign-in state; unknown/expired tokens count in the login
limiter; `user_invited`/`invite_accepted`; `flotila invites`, Users page, `Invite.svelte`;
`server/invites.go`, `store/invites.go`, docs/guide/sign-in.md); response
headers per service (a service's `headers`: `set`, `remove` and a
`security` preset (HSTS, nosniff, Referrer-Policy, X-Frame-Options, set
only when the app sent none) as service meta `flotila_hdr_<n>` +
`flotila_hdr_remove`, one deferred `header` block in the edge's route;
values without `"` `\` `{` `}`, hop-by-hop refused; Edge page routes,
Terraform `services.headers`; `app/headers.go`, docs/guide/edge.md); .env
import (`internal/dotenv`: comments, `export`, quotes with escapes,
multiline, errors by line without the text, duplicates; `POST
/api/import/dotenv` previews keys by line, against `?app=` or a group
added/changed/unchanged by the stored values (deployer), never values;
PATCH `env_import` `{dotenv, remove_missing}` on apps and env groups =
one env patch, one history version; `flotila env import [-g] [-replace]
[-dry-run] FILE|-`, `EnvImport.svelte`; `server/dotenvimport.go`,
docs/guide/env.md); path
routing (a web service's `path` prefix + `strip_prefix`: services of an app
or apps of one project share a domain, meta `flotila_path`/`flotila_strip`,
one site per domain with a `handle` per service, longest prefix first,
error pages by the `flotila_route` var; domain + path once, other projects'
domains refused in putApp (`server/paths.go`); not with sign_in,
sleep_after, slo, redirect_from, RPS autoscaling; traffic filtered by path;
`app/paths.go`, `render/edgetmpl_test.go` renders the whole edge template,
docs/guide/edge.md); build image retention (hourly under a lease: per app
the newest `source.keep_images` build tags (default 20, cluster default in
`flotila/registry/retention`) plus those in use (app records, deploy
records, running allocations' versions, undeployed builds), deleted by
digest through the registry API, never `buildcache` or a digest a kept tag
shares, deleted apps' repositories from the catalog; zot keeps every tag
and GCs blobs; `GET/DELETE /api/apps/{id}/images`, `/api/registry/retention`
(+ `/run`), Images card on the Builds tab, Image retention on Components;
`server/imageretention.go`, `registry/retention.go`, `store/imageretention.go`,
docs/guide/builds.md); control plane metrics (`GET /metrics` in the Prometheus
text format with a bearer scrape token: `FLOTILA_METRICS_TOKEN` or generated
into `flotila/metrics-token`, copied to
`nomad/jobs/flotila-autoscaler/autoscaler/prometheus` for the autoscaler's
scrape job `flotila`; requests by ServeMux pattern and code with latency,
loops through `loopRun` (runs, logged errors, duration), leases via
`store.OnLease`, events, webhooks, schema/read-only; `internal/metrics`,
`server/cpmetrics.go`; Control plane card on the Cluster page from
`GET /api/cluster/control-plane`, per replica; docs/guide/cluster.md); CORS
per service at the edge (a web service's `cors`: origins exact or
`https://*.<domain>` (one label) or `*` alone, methods, headers, expose,
credentials (not with `*`), max_age; a regexp built in Go from validated
origins in meta `flotila_cors_origins_<n>`, a `header_regexp Origin`
matcher gates the echo, preflights answered with 204 before auth, app's
`Access-Control-*` replaced, `Vary: Origin`; inside each path handle;
Edge page routes, Terraform `services.cors`; `app/cors.go`,
`render/cors_test.go`, docs/guide/edge.md); path redirects and
rewrites per web service (`redirects` `{from,to,code}` like a static site's,
`rewrites` `{from,to}`; `from` a path or `prefix*`, `{path}` the matched
rest; a `(?i)` regexp built in Go, `path_regexp` + `redir`/`rewrite` inside
the service's route after the access rules and before `strip_prefix`,
redirects first-match, rewrites chained; at most 100, packed into
`flotila_redir_<n>`/`flotila_rw_<n>` (6 keys of 500 bytes); Edge page
routes, Terraform `services.redirects`/`rewrites`; `app/redirects.go`,
`render/redirects_test.go`, docs/guide/edge.md); global
search (`GET /api/search?q=&limit=`: projects, environments, apps, services,
domains, databases, status pages, checks, users/teams for admins, filtered
by `identity.sees` like the lists, specs only via `store.GetSpec`, ranked
exact/prefix/word/substring with `match`, 8 per type; the command palette
(Ctrl/⌘K) with debounced server search, recent items in localStorage, quick
actions logs/shell/redeploy (`PATCH restarted`)/SQL console; `flotila open
TERM`, MCP `search`; `server/search.go`, `CommandPalette.svelte`,
docs/guide/ui.md); own TLS certificates per domain
(`GET/POST/DELETE /api/projects/{p}/certificates`, project admin, `GET
/api/certificates` admin: PEM chain + key checked with crypto/x509 (key match,
chain order, SANs cover the domains, not expired), only names the project may
use; stored in the edge's caddy group variable `nomad/jobs/flotila-edge/caddy`
(`cert_<slot>`, `meta_<slot>`, `sites`, one CAS write), 16 template slots render
`secrets/certs/<n>.pem` and reload Caddy with `--force`, a site uses `tls <file>
<file>` for its name or its parent's wildcard; Edge page `source: acme|uploaded`,
`cert_expiring` alert, Certificates card in project settings; `app/certs.go`,
`store/certs.go`, `server/certs.go`, `render/edgecerts_test.go`, docs/guide/edge.md); file copy (`flotila cp [db:]p/e/name[/svc][:alloc]:/path`
both ways: `GET/PUT /api/{apps,dbs}/{id}/files?path=` a tar stream through
exec without a TTY (`tar -cf -`/`tar -xf -` in the container, an `sh` probe
`…/files/stat` first: 404/422 "tar not found"), uploads re-encoded entry by
entry with `internal/tarsafe` (no absolute, `..`, through-symlink, devices),
the CLI extracts under the same rules, `max` 1 GiB default, errors after
the stream in the trailer `X-Flotila-Error`; deployer (dbs admin), a
one-line recording + `file_copy` event, 412 like exec; the terminal's Files
dialog, `web/src/lib/tar.js`; `server/filecopy.go`, `cmd/flotila/cp.go`,
docs/guide/cli.md); memory oversubscription (a service's `memory_max_mb`
>= `memory_mb`, <= 64 GiB, rendered as the task's `memory_max`; putApp
refuses a new or raised one with the `nomad operator scheduler set-config`
hint while Nomad's scheduler has it off, config cached 30 s and re-read on
a refusal; quotas/costs count the reservation, `memory_high` compares with
the limit, explain's OOM names it, policy `max_memory_max_mb`, right-sizing
reservation from p95 + limit from the peak (`suggested_max`), compose
reservations + limits, `GET /api/system` `memory_oversubscription`,
`/api/cluster` `scheduler`; `app/memory.go`, `server/memorymax.go`,
docs/guide/concepts.md); build watch paths (a git app's
`source.watch_paths`: globs with `**` and `!` excludes, `app/watchpaths.go`;
pushes whose changed files (payload, or the connection's compare API when
truncated) match none start no build, recorded in
`flotila/skipped-builds/<app>` and listed as status `skipped` with the
reason on the Builds tab, `build_skipped` event; unknown files build;
manual builds and deploy hooks always build; Terraform `source.watch_paths`;
`server/watchpaths.go`, `store/skippedbuilds.go`, docs/guide/builds.md); build arguments and secrets (a git source's
`build_args`: plain, base64 in the script, `--opt build-arg:` or Railpack
plan variables, in deploy diffs; `build_secrets`: names of the app's env
keys, resolved values copied at build start into the build group's
variable `nomad/jobs/flotila-build-<app>/build`, a template file per name
under `/secrets/build` as `--secret id=NAME,src=`, missing names 422 at
save and build; UI source form, Terraform `source.build_args`/
`build_secrets`; `app/buildargs.go`, `render/buildargs.go`,
`server/buildargs.go`, docs/guide/builds.md); postgres extensions per database (a database's
`pg_extensions`: the contrib allow list `app.PGContrib` plus the image's
extension, `CREATE EXTENSION IF NOT EXISTS` through exec on save when the
primary runs, else retried by the maintenance loop until in
`ext_applied` of `flotila/db-maintenance/<db>`; never dropped on removal,
`DELETE /api/addons/{id}/extensions/{name}` for the project's admin without
CASCADE; `GET /api/addons/{id}/extensions` available/installed with versions,
Extensions card, form checkboxes, export, Terraform `pg_extensions`;
`app/pgext.go`, `server/pgext.go`, docs/guide/databases.md); token IP allowlists and a session policy (API
tokens' and CI trust rules' `allow_ips`: up to 20 CIDRs, 403 + a `DENY-IP`
audit event once a minute per credential and address, the client address
from `X-Forwarded-For` only through trusted peers (private ranges, Nomad
nodes, the edge's `TRUSTED_PROXIES`, `FLOTILA_TRUSTED_PROXIES`) read right
to left, `PATCH .../tokens/{id}`, allowlisted tokens make tokens only
inside their list, `flotila tokens create|allow -allow-ip`, Terraform
`flotila_ci_trust.allow_ips`; `flotila/session-policy` idle timeout +
lifetime checked against the session record, 401, `ends` in the sessions
lists, Session policy card on the Users page; `server/clientaddr.go`,
`server/sessionpolicy.go`, docs/guide/sign-in.md); app clone (`POST /api/apps/{id}/clone`: the spec
into another environment/project/name through `gated("app.put")` as the
caller, deployer in both, domains only when given (`Service.DropDomainSettings`
drops what needs one), env values and secret files only for the source
project's admin, links re-pointed by database name or dropped, backups not
copied, `suspend_cron`; Clone dialog on the app page, `flotila apps clone`,
MCP `clone_app`; `app/clone.go`, `server/appclone.go`, `CloneApp.svelte`,
docs/guide/promote.md); sidecar and init tasks (a service's `sidecars`:
name (not `app`/`depends-on`), image, command, lifecycle `sidecar`/`init`/
`post_stop` as Nomad prestart/poststop hooks in the service's group, own
`env` + `inherit_env` (the app task's env and link templates), cpu/memory;
no `image` = the app's (`App.SidecarImage`, `inherit_env` then defaults to
true, #674; compose one-shot services become init tasks or the release
command, `compose/oneshot.go`);
pull credentials per task at `PullAuthTaskPath`, `pullAuthCopies`; quotas
and costs by `GroupCPU`/`GroupMemoryMB` (Nomad's sizing), policies check
their images; `?task=` on logs/exec/files, status `tasks` per instance,
explain's `task`; `flotila logs|exec|cp -task`, MCP `app_logs` `task`,
Terraform `services.sidecars`; `app/sidecars.go`, `render/sidecars.go`,
docs/guide/sidecars.md); pinned backups (`POST/DELETE
/api/{dbs,apps}/{id}/backups/{snapshot}/pin`: restic tag `flotila-pinned`
via a one-shot `flotila-pin-<id>` job, every scheduled forget with
`--keep-tag flotila-pinned` (`render.KeepPinned`, the copy too), notes and
who in `flotila/backup-pins/<id>` keyed by the snapshot's first ID
(`original`); `POST …/backups {"pin":true,"note"}` records the forced
child job as pending, the reconcile loop tags its run's snapshots in both
repositories; a project's `backups.max_pinned` (default 10) per
repository; `flotila addon backup -pin`, `db pin|unpin`; `app/backuppins.go`,
`store/backuppins.go`, `server/backuppins.go`, `render/backuppins.go`,
docs/guide/databases.md); platform jobs re-rendered after an upgrade
(database/app backup, drill and WAL jobs registered with meta
`flotila.spec` = `render.SpecHash`; once per control-plane version under a
lease the existing ones whose hash differs are re-registered through the
save's sync functions, a periodic one with a run in progress skipped and
retried every 30 min, `flotila/rerender` records the run, `jobs_rerendered`
event, health check `rerender`, `GET/POST /api/system/rerender`, Platform
jobs card on Components; a pin re-registers its backup job;
`render/spec.go`, `server/rerender.go`, `store/rerender.go`,
docs/guide/upgrading.md); live usage (`GET /api/usage?project=&environment=`:
a row per app service and database with instances running/desired, CPU and
memory used now summed over the running allocations' metrics against the
reservation (+ `memory_max_mb`), restarts of the current instances, status;
one job list, one allocation list, two Prometheus queries; `flotila top`
redraws it with ANSI (`-sort`, `-n`, `-once`, `-json`), Live usage card on
the project page; `server/usage.go`, `cmd/flotila/top.go`, docs/guide/cli.md); restoring single tables (postgres, mysql, mariadb:
`POST /api/addons/{id}/restore` with `tables`, `target` rename
(`<table>_restored_<time>`) or original, `replace` rows after a pre-restore
dump backed up with tag `pre-restore--<db>` in the same job; postgres
`pg_restore -L` of a list + awk rename + `psql -1`, mysql awk over the dump;
`GET .../backups/{snapshot}/tables` by a short job, cached in
`flotila/backup-tables/<db>`; admin, audited; restore dialog's "Only these
tables", `flotila addon restore -table`; `app/tablerestore.go`,
`render/tablerestore.go`, `server/tablerestore.go`, docs/guide/databases.md); scheduled node maintenance (windows per node:
start, duration, reason, drain deadline, `force` when no other eligible
node in the pool; a loop every 30 s drains the node at the start and lifts
the drain at the end or on end now, status changes check-and-set then
applied, waits for a rolling upgrade on the node; `node_down` muted for
nodes in an active window, `node_maintenance` events; records in
`flotila/node-maintenance/<id>`, Maintenance card and button on the
Cluster page, `flotila nodes maintenance`; `server/nodemaint.go`,
`store/nodemaint.go`, `NodeMaintenance.svelte`, docs/guide/cluster.md); saved log
searches (`GET/POST/DELETE /api/logs/searches`: the log search's filters, never LogsQL,
under a name, own in `flotila/log-searches/user/<name>` or shared with a project (its
deployers) in `flotila/log-searches/<project>`, 50 each, CAS writes, run through
`logFilter` as the runner; `POST .../{id}/alert` makes a `log_match` rule (admin);
Saved searches card on the Logs page, `flotila logs search [-saved|-save|-list]`;
`server/logsearches.go`, `store/logsearches.go`, `SavedLogSearches.svelte`,
`cmd/flotila/logsearch.go`, docs/guide/logs.md);
two-factor policy (`flotila/2fa-policy`: `enabled`, `roles` by the user's
highest role or everyone, `grace_days` from `since` or the account's
creation, `exempt_sso` for SSO-only accounts; a covered session without
TOTP or a passkey after the grace gets 403 `2fa_required` from `need()`
except `/api/me`, `/api/me/totp|passkeys|sessions`, also refused by MCP,
edge sign-in and private status pages; tokens never; `two_factor` on
`/api/me`, `two_factor_policy` on users, the `two_factor` health check;
`GET/PUT /api/two-factor/policy`, Users page card, setup page in the UI;
`server/twofapolicy.go`, `TwoFactorPolicy.svelte`,
`TwoFactorRequired.svelte`, docs/guide/sign-in.md);
scheduled deploys (`POST /api/apps/{id}/scheduled`: `at` up to 30 days
ahead and a PATCH body or `redeploy`, in `flotila/scheduled-deploys/<app>/<id>`
with the patch in its own item, never listed; a loop under a lease sends due
ones through `asHook` → `need()`/`gate()`/`patchApp` as the creator with the
lower of the recorded and current project role, a freeze (423) retried every
minute for a week, a protected environment's approval counts as done;
`deploy_scheduled`/`scheduled_deploy_done|failed`, cancel by DELETE, Scheduled
deploys card on the app page, `flotila deploy -at|-scheduled|-cancel`;
`server/scheduleddeploys.go`, `store/scheduleddeploys.go`,
`ScheduledDeploys.svelte`, docs/guide/scheduled-deploys.md);
request body limit and proxy timeouts per web service (`limits`: `max_body`
1KiB-10GiB, `dial_timeout`/`read_timeout`/`write_timeout`; one meta value
`flotila_limits` re-printed from parsed values, Caddy's built-in
`request_body max_size` + a `header_regexp Content-Length` 413 from
`app.LargerThan` before the body is read, `reverse_proxy transport http`
timeouts on the service's and its canary's proxy, inside the path handle;
Edge page routes, Terraform `services.limits`; `app/limits.go`,
`render/limits_test.go`, docs/guide/edge.md); database configuration parameters (a database's `params`: allow
lists per kind in `app.ParamDefs` with types (int, float, bytes,
duration, bool, enum, chars), stored canonical, JSON numbers/booleans
accepted; managed ones (`app.ManagedParams`: preloads,
performance_schema, maxmemory, replication, ports) refused with the
field to use; rendered after the platform's options by `PGArgs`/`MyArgs`/
`MongoArgs`/`RedisArgs` (HA members too), caches below `memory_mb`,
`max_connections` bounds the pooler; `GET /api/addons/{id}/params` with
current values through exec, `GET /api/addon-params/{kind}`; plan note on
a change, export, Terraform `params`; `app/dbparams.go`,
`server/dbparams.go`, `DbParams.svelte`, `DbParamsEditor.svelte`,
docs/guide/databases.md);
pausing apps (`POST /api/apps/{id}/pause|resume`, deployer: `App.Paused`
renders every service with count 0 and scaling off, `paused_counts` keeps
the counts (an autoscaled one's live count, deployed back through
`App.ResumeCounts`), `suspend_cron` suspends cron entries until the
resume; the domains join the edge's `SLEEPING` list and `/wake/_domain/`
answers a maintenance page, a "Starting" page for `sleepGrace` after the
resume; sleep/schedule loops skip it, service_down/crash_loop and the
edge alerts ignore it, quotas/costs count its volumes only, the resume
checks the quota; `app_paused`/`app_resumed` events; Pause/Resume on the
app page, Paused badge, `flotila apps pause|resume`, MCP
`pause_app`/`resume_app`; `app/pause.go`, `server/pause.go`,
docs/guide/pausing.md);
apps that deploy another app's builds (`source.from_app`: a git app of the
same project, any environment; the reconciler reads the source's build job
for a follower and deploys through its own freezes/approvals/signatures,
`App.Builds()` vs `FollowsApp()`, its Builds tab = the source's, builds and
uploads 409, hooks only redeploy, no chains, a source with followers stays
a git app, deleting it detaches them into image apps with `warnings`,
retention keeps followers' images, env copies re-point, apply orders
followers last; Terraform `source.from_app`; `app/fromapp.go`,
`server/fromapp.go`, docs/guide/builds.md);
app and database notes (Markdown up to 32 KiB in `flotila/notes/<id>` with
the last editor, the previous 10 versions in slots
`flotila/note-versions/<id>/<n%10>`; `GET/PUT /api/{apps,dbs}/{id}/notes`
(viewer reads, deployer writes, `version` → 409 on a conflict),
`.../notes/versions/{n}`; Notes card on the overview with an editor,
preview and history through `Markdown.svelte`; global search type `note`;
export/apply `notes`, planned as changes of kind `notes`; removed with the
app or database; `server/notes.go`, `store/notes.go`, `Notes.svelte`,
docs/guide/ui.md); stale secret reminders (a
project's `secrets` `max_age_days` + key patterns, default `*_KEY`/
`*_SECRET`/`*_TOKEN`/`*PASSWORD*`; each key's last change kept in item
`keys` of the env history variable and of env group variables, older
ones estimated from the variable's creation; `GET
/api/projects/{p}/stale-secrets`, `GET /api/apps/{id}/env/ages`,
`secret_stale` alert `<owner>/<KEY>@<period>` with earlier periods kept
firing, digest line, `flotila env stale`, Terraform
`flotila_project.secrets`; `app/stalesecrets.go`,
`server/stalesecrets.go`, `EnvKeyAges.svelte`, `StaleSecrets.svelte`,
docs/guide/env.md);
credentials in env values (#753: values of keys the secret patterns
do not name checked against credential formats by `app.CredentialKind`
(LooksSecret's patterns) on app/env group saves and the .env preview:
`warnings` with key + kind, never values; such keys masked, in stale
secret reminders (`EnvKeyChange.Credential`, worked out when read, never
stored) and the checklist's `env_credentials`; an app's `secret_keys`/
`not_secret_keys` (KEY or `<service>:KEY`) override both, in export and
Terraform; `app/credentials.go`, `server/credentials.go`,
`web/src/lib/credentials.js`, docs/guide/env.md);
Qdrant as a service kind (`qdrant`: the generated password is the API key
`QDRANT__SERVICE__API_KEY`, gRPC port `grpc` as the Consul service
`<id>--grpc`, links `QDRANT_URL` + `QDRANT_API_KEY`, credentials `api_key`/
`grpc_url`; backups a snapshot per collection + aliases through the REST API
in the curl image, restored by snapshot upload with priority snapshot,
`render/qdrant_*.sh`; insights of collections read by the control plane
over HTTP (the image has no curl), `server/qdrantinsights.go`,
`QdrantInsights.svelte`; `flotila proxy -grpc`; compose import maps
`qdrant/qdrant`; docs/guide/databases.md); Redpanda as a service kind
(`redpanda`: one broker, SASL/SCRAM user `app` enforced on every Kafka
listener and the Admin API (loopback only), `.bootstrap.yaml` +
`RP_BOOTSTRAP_USER` from the variable, own `redpanda.yaml` without HTTP
Proxy/Schema Registry, volume owned by uid 101 (`app.VolumeUID`);
listeners `internal` advertising the Consul address, `proxy` advertising
`127.0.0.1:9092` for `flotila proxy` (fixed local port), `local` for rpk;
links `KAFKA_BROKERS` (host:port) + `KAFKA_USERNAME`/`KAFKA_PASSWORD`/
`KAFKA_SASL_MECHANISM`; no backups; insights of topics, partitions and
consumer group lag by `rpk … --format json` through exec with credentials
from env; compose import maps `redpandadata/redpanda`; `render/redpanda.go`,
`server/redpandainsights.go`, `RedpandaInsights.svelte`,
docs/guide/databases.md); database refresh (a database's
`refresh`: `from` another database of the project and kind with backups,
`schedule` cron UTC at most hourly or on demand `POST /api/addons/{id}/refresh`
(admin, 202), `mask` with the source's rules, `stop_apps` pauses the linked
apps as `refresh:<db>` and resumes them; a loop every 15 s under a run
lease restores the source's newest backup with the normal restore job,
runs in `flotila/db-refresh/<db>` (last 20), `db_refreshed`/
`db_refresh_failed`; set or changed only by the project's admin, refused
for a protected environment on save and at each start; Backups tab card,
form section, `flotila addon refresh [-status]`, Terraform `refresh`;
`app/dbrefresh.go`, `server/dbrefresh.go`, `store/dbrefresh.go`,
`DbRefresh.svelte`, docs/guide/databases.md);
multi-platform builds (a git source's `platforms`: at most 4 of an allow
list, `--opt platform=` to BuildKit for an image index, the build checks
`buildctl debug workers` first and names the missing QEMU binfmt handler;
services, cron, release and runs constrained to `${attr.cpu.arch}` of the
platforms, putApp refuses pools with nodes of none of them (autoscaled
pools trusted), node `arch` on the Cluster page and `archs` in
`/api/pools`; retention lists an index's platforms and drops its platform
manifests' `.sig` tags, signed builds sign the index and each platform
(`cosign.AttachAll`); followers get no constraint; Terraform
`source.platforms`; `app/platforms.go`, `render/buildargs.go`,
`render/placement.go`, `server/platforms.go`, docs/guide/builds.md); UDP services at the edge (a
service's `udp_port`: caddy-l4 `udp/:<port>` listeners in the same `layer4`
block with `udp/` upstreams, tag `flotila.udp=<port>`, one port range and
uniqueness map with `tcp_port` (`app.EdgePorts`, `server/tcp.go`), no
check unless its own `health`, bootstrap.sh opens 10000-10999/udp; Edge page
`protocol`, app chip, Terraform `services.udp_port`; `app/udp.go`,
`render/udp_test.go`, docs/guide/edge.md); bulk actions on apps
(`POST /api/apps/bulk`: up to 50 IDs, redeploy (`PATCH restarted`), restart
(Nomad allocation restart in place, also `POST /api/apps/{id}/restart`),
pause, resume, scale (`counts` per service name), env_set/env_unset; each
app through its own route in-process as the caller in `need()` (role,
approvals 202 per app, freezes, policies, audit), no-op changes skipped, a
result per app; checkboxes + action bar in the environment's List view,
`flotila apps bulk`, MCP `bulk_apps`; `server/bulk.go`,
`BulkActions.svelte`, docs/guide/bulk-actions.md); API token scopes (`scopes` on
tokens and CI trust rules: read, deploy, env, logs, exec, db, admin;
`routeScopes` maps every ServeMux pattern behind `need()` to one, checked
against `r.Pattern` after the role (a new route needs an entry:
`TestRouteScopes`), read comes with any scope, none = the role alone; env
changes in `putApp` need `env`, explain drops log lines without `logs`;
tokens made by a scoped token stay inside; `flotila tokens create -scope`,
Terraform `flotila_ci_trust.scopes`, token dialog and CI rule form;
`server/scopes.go`, docs/guide/sign-in.md); API rate limits (token
buckets per credential (session, API token, CI rule, deploy hook) and
class read/write/exec, per client address for routes without sign-in and
failed authentication (`s.open`, class `auth`), checked in `need()` after
authentication; limits per minute in `flotila/rate-limits` (defaults
1200/300/300/300, 0 = none), cached 30 s, counted per replica in memory;
429 + `Retry-After`, `RATE-LIMIT` audit once a minute per credential and
class, `flotila_api_rate_limited_total{class}`; root token, dev mode and
in-process calls (`withInternal`) exempt, MCP tools counted, `/_flotila/`
not limited; `GET/PUT /api/rate-limits`, Rate limits card on the Users
page; `server/ratelimits.go`, `RateLimits.svelte`, docs/guide/sign-in.md);
Terraform data sources (`flotila_project`, `flotila_environment`,
`flotila_app`, `flotila_apps`, `flotila_addon`: existing endpoints only,
apps/databases filtered by environment in the provider, a database's
`host`/`port`/sensitive `url` from `GET /api/addons/{id}/credentials`, null
with a warning when the token may not, `credentials = false` skips it;
tested against a fake API by calling Read directly;
`terraform-provider-flotila/internal/provider/data_source_*.go`,
docs/guide/as-code.md);
OpenAPI description (`GET /api/openapi.json` for viewers: OpenAPI 3.1
generated from the embedded `server.go`'s `mux.HandleFunc` lines (method,
path, role, gate, handler, comment) + `routeScopes`, schemas by reflection
over JSON tags for the main records (`openAPIBodies`), built once; a unit
test checks every need() route is in it and every route has a line in
docs/reference/api.md; download on the Account page; `server/openapi.go`,
`OpenApiDownload.svelte`, docs/reference/api.md#openapi);
`flotila api [METHOD] /api/PATH` (#903: `-d JSON|@FILE|-`, `-H`, `-i`,
`-list [TEXT]` from the OpenAPI description; only `/api/` of the configured
server, no redirects followed; `cmd/flotila/api.go`,
docs/guide/cli.md#calling-the-api);
imports from Heroku and Render (`internal/paasimport`: Procfile + app.json
→ one app built with Railpack, `web` port 5000, `release` the release
command, formation sizes, env with generated secrets and `${NAME}`
placeholders, heroku-postgresql/redis add-ons as linked databases;
render.yaml → an app per service, crons joined to the app of the same
code, Postgres/Key Value databases, `fromDatabase` links, `envVarGroups`,
disks, plans as resources; `POST /api/import/heroku|render`, `flotila
import heroku|render`, tabs on the import page `#/import?from=`;
`server/paasimport.go`, `cmd/flotila/paasimport.go`, docs/guide/import.md;
Kubernetes manifests (#683): `internal/k8simport` writes a compose
document (workloads named after their Service, env from ConfigMaps/
Secrets with `$(VAR)` and `*.svc.cluster.local` names rewritten, mounted
keys as configs/secrets, claims as nocopy volumes, init containers as
one-shots, migration Jobs as restart "no") and converts it with
`compose.ConvertDoc`; `compose.Hooks` add probes, sidecars, Ingress
paths and CronJobs; `POST /api/import/kubernetes`, `flotila import
kubernetes -f FILE|DIR|-`, tab `#/import?from=kubernetes`);
GPUs and ephemeral disk per service (a service's `gpu` `{count 1-8, vendor,
model}` as the app task's `device "<vendor>/gpu"` (or `gpu`) with a
`${device.model}` regexp constraint, `disk_mb` as the group's
`ephemeral_disk`; putApp refuses a new or changed `gpu` no ready node has
enough healthy devices for, from the node list with resources cached 30 s
and re-read before a refusal; quotas `gpus`, pricing `gpu_hour` (730 h a
month, `Cost.GPUs`), node devices with use on the Cluster page, explain
names the devices on a device placement failure; Terraform `services.gpu`/
`disk_mb`, `quota.gpus`; `app/gpu.go`, `render/gpu.go`, `server/gpu.go`,
docs/guide/concepts.md);
database minor version updates (a database's `updates`: `minor`
off/notify/apply + a `window` cron/duration/time zone; a loop under a
check-and-set claim lists the image's tags every 6 h (`s.dbTags` in tests),
newest tag of the same major and shape by `registry.NewestInSeries`
(`app.MinorSeries`: postgres/redis/valkey 1 number, others 2; floating
tags reported), `db_update_available` once per tag; apply in the window or
`POST /api/addons/{id}/update` (deployer): pre-update backup, replicas first
via `Database.Updating` (`MemberImage`, `render/ha.go`), then the primary,
each step waiting for its job version's deployment, a failure writes the
old tag back; runs in `flotila/db-updates/<db>`, `db_updated`/
`db_update_failed`; Minor version updates card and form section,
Terraform `updates`; `app/dbupdates.go`, `server/dbupdates.go`,
`store/dbupdates.go`, `DbUpdates.svelte`, docs/guide/databases.md);
per-service env (a service's `env` over the app's env and groups for that
service only, write-only, stored in `flotila/service-env/<app>` (an item
per service, never in the record or `nomad/jobs/<app>`), GET
`service_env_keys`, a PUT keeps it by service name, PATCH
`services.<svc>.env` per key, `env_import.service`; an app with service
env is always resolved: `ResolvedEnv.Services` per service with its own
`${{db.URL}}` links (`App.ServiceLinks`), written to the service's `_env`;
history, key ages and stale secrets as `<service>:<KEY>` (`app.FlatEnv`),
`env` token scope, deploy diff/compare hashed, promote/clone keys, export
keys only, templates params; `flotila env set|unset|import -s`, Terraform
`services.env`, env card per service, form's Service env; `app/svcenv.go`,
`store/svcenv.go`, docs/guide/env.md);
cron run history (a loop under a lease every 30 s copies each run of a
cron entry (children of its periodic job) into
`flotila/cron-runs/<app>/<entry>` when seen running and when final: exit
code, error, the last 10 lines of stdout/stderr read with `ReadAt`; 30
days, 150 runs, tails on the newest 20, a 48 KiB check; removed with the
entry; `GET /api/apps/{id}/cron/{name}/runs` (scope logs) merged with
Nomad's live runs, stats; a cron entry's `max_duration`/`grace` raise the
alerts `cron_slow` (newest run too long) and `cron_missed` (no run within
grace after the next scheduled time after the newest run, `since` or the
job's submit time); History on the Cron tab with the recorded log as
fallback, form fields, `flotila cron [runs|run]`; `server/cronruns.go`,
`store/cronruns.go`, `cmd/flotila/cron.go`, docs/guide/cron.md);
environment schedules (`PUT /api/projects/{p}/environments/{env}/schedule`
admin: `pause`/`resume` cron entries in a `time_zone`, `exclude`,
`suspend_cron`; record + applied `state` (`done` apps) in
`flotila/env-schedules/<project>/<env>`, a loop under a lease applies a new
entry once per app through `pauseAs`/`resumeAs` with `Pause.Origin`
`schedule` (a scheduled resume never ends a pause by hand), apps added
later included, `POST .../schedule/override` (deployer) until the next
entry, freezes ignored, protected environments 422, `env_paused`/
`env_resumed`; Environment schedules card + chip on the project page,
`flotila env schedule`; `app/envschedule.go`, `server/envschedule.go`,
`store/envschedules.go`, `EnvSchedules.svelte`, docs/guide/pausing.md);
deleting an app with its add-ons (the impact's `addons`: the ones only it uses, `onlyAddons` in
`server/deleteimpact.go`; the UI and `flotila apps delete -addons` delete them after the app);
trash for deleted apps and databases (a project's `trash_days`, default 7,
0 off: DELETE stops them (`stopApp`/`stopDB`: job, Consul, edge, backup,
cron and build jobs) and moves the record to
`flotila/trash/<project>/<env>/<name>`, env/files/password/link variables/
volumes/backups kept, the name refused (409) while there; `GET
/api/projects/{p}/trash`, `POST .../trash/{id}/restore` (record back +
`putApp`/`putDB`, routes/domains/edge ports re-checked first, 409),
`DELETE .../trash/{id}` purges like the old delete (`removeApp`/`removeDB`);
a loop under per-entry CAS leases purges expired ones; `?purge=true` skips
it (project admin); environment/project teardown purges; `trashed`/
`trash_restored`/`trash_purged` events; Trash card in project settings,
`flotila trash list|restore|purge`, Terraform `trash_days`; `app/trash.go`,
`store/trash.go`, `server/trash.go`, docs/guide/trash.md);
graceful shutdown per service (a service's `shutdown`: `timeout` 1s-30m
as the app task's `kill_timeout`, `signal` SIGTERM/SIGINT/SIGQUIT/SIGHUP/
SIGUSR1/SIGUSR2/SIGWINCH (`quit` stored as `SIGQUIT`) as `kill_signal`,
`delay` 0-5m as the group's `shutdown_delay` (Consul deregistration, so
out of the edge, before the signal); sidecars keep Nomad's defaults;
bootstrap.sh sets the clients' `max_kill_timeout = "30m"`; deploy diff,
export, compose `stop_grace_period`/`stop_signal`, Render
`maxShutdownDelaySeconds`, Terraform `services.shutdown`, UI service form
"Graceful shutdown" + chip; `app/shutdown.go`, `render/shutdown.go`,
docs/guide/concepts.md); entrypoint overrides (a service's,
sidecar's or cron entry's `entrypoint` as the Docker driver's `entrypoint`,
release/runs/cron without their own take the first service's
`App.BatchEntrypoint`, compose `entrypoint` mapped, Terraform
`services.entrypoint`; `app/entrypoint.go`, docs/guide/concepts.md#entrypoint-and-command); volume seeding (a
volume's `seed`: a prestart task `flotila-seed` in the app's image as root copies the
image's directory into the volume while it is empty, mounted at
`/flotila-seed/<name>`, pull credentials at its own task path; compose named
volumes without `nocopy` get it; `app/volumeseed.go`, `render/volumeseed.go`,
docs/guide/concepts.md#filling-a-volume-from-the-image).
database health alerts (a loop under a lease measures postgres, mysql and
mariadb at most once a minute per database through exec: client
connections against `max_connections`, the oldest open transaction or
running statement (dumps and maintenance left out), each replica's lag via
`dbMembers` (a postgres replica with nothing to replay is caught up);
latest values in `flotila/db-health/<db>`, alerts `db_connections` (80%),
`db_long_transaction` (1800 s, unit `s`), `db_replication_lag` (60 s, a
replica not replicating is over any threshold); `GET /api/addons/{id}/health`
with the thresholds of the rules in force and the database's alerts, the
statement only for deployers with the `addons` scope; Health card on the
database overview; `server/dbhealth.go`, `store/dbhealth.go`,
`DbHealth.svelte`, docs/guide/notifications.md).
`store/trash.go`, `server/trash.go`, docs/guide/trash.md); imports of
external databases (`POST /api/addons/{id}/import` admin with a URL: postgres,
mysql, mariadb, mongodb, redis, valkey; a per-kind allow list of query
parameters, the password only in the job's variable
`nomad/jobs/flotila-import-<db>` (removed at the end, output shown with
passwords replaced only while it exists); a one-shot job in the database's
image: `fetch` dumps (pg_dump, mysqldump/mariadb-dump without DEFINERs,
mongodump, `redis-cli --rdb` or a DUMP/RESTORE key copy through Lua into a
throwaway server) and `restore` loads with `restoreScript`; pre-import
backup unless `skip_backup`, row counts per table on both sides for SQL
kinds (`mismatched` reported); runs in `flotila/db-imports/<db>` (last 10)
advanced by a loop under a lease, `DELETE` cancels, `db_imported`/
`db_import_failed`; Backups tab card + Import dialog, `flotila addon import
[URL|-]`; `app/dbimport.go`, `render/dbimport.go`, `server/dbimport.go`,
`store/dbimports.go`, `DbImport.svelte`, docs/guide/databases.md).
`store/trash.go`, `server/trash.go`, docs/guide/trash.md); optimistic
concurrency and idempotency keys (GET app/db/project answers `ETag` + an
`etag` field: a hash of the stored spec (an app's also its env/service env
variables' indexes, no values); PUT/PATCH/DELETE with `If-Match` answer 412
`etag_mismatch`, the write check-and-set on the modify index the check saw
via the records' transient `Expect`; `GET /api/projects/{project}`; plans carry
an `etag` (plan ID + records' ETags) that apply checks as If-Match; creating
POSTs wrapped in `s.idempotent` (builds, runs, backups, restores, dumps,
imports, tokens): first response kept 24 h in `flotila/idempotency/<hash of
credential+key>`, AES-GCM sealed with a key derived from the key, replayed
with `Idempotent-Replayed`, 422 another request, 409 while pending, purged by
a loop under a lease; `flotila env set` and `apply` send If-Match; the forms'
`ConflictDialog.svelte`; `store/etag.go`, `store/idempotency.go`,
`server/etag.go`, `server/idempotency.go`, docs/reference/api.md).
`store/trash.go`, `server/trash.go`, docs/guide/trash.md); node meta
(`GET/PATCH /api/cluster/nodes/{id}/meta` admin: Nomad's dynamic node meta
API read from the client, entries with `source` config/api, `overrides`,
`removed` (a config key hidden by a null), set keys in the placement key
format, values <= 512, `flotila_*`/`connect.*` reserved (409 without
`confirm`), node must be ready; audited, `node_meta_changed` event; the
node list's `meta` from Node.Info (~10 s lag), labels on the node row and
a Meta dialog on the Cluster page, `flotila nodes meta NODE k=v k- [-yes]`;
`server/nodemeta.go`, `NodeMeta.svelte`, docs/guide/cluster.md).
deploy markers on metric charts (`GET /api/{apps,dbs}/{id}/markers?from=&to=`:
an app's deploy records classified by their spec diff (deploy, rollback,
restart, scale, pause/resume, sleep/wake) plus the event log (failed
deploys, in-place restarts; database changes, restores, updates,
failovers, refreshes; deploy kinds only before the oldest record), read
cached 30 s per replica, at most 31 days and 200 markers; dashed lines
with a tooltip in `TimeChart` (metrics history, custom metrics, traffic,
SLO burn), a Markers switch remembered in localStorage;
`server/markers.go`, `web/src/lib/markers.svelte.js`,
`MarkersToggle.svelte`, docs/guide/ui.md);
app activity timeline (#731: `GET /api/apps/{id}/activity?before=&limit=&kinds=`,
nothing stored: deploy records classified like the markers with the changed
setting paths, env history keys, incident records and the app's events
(builds, failed/verified deploys, approvals, alerts, cron failures, restarts,
notes, other audited writes), ordered by (time, key) with a base64 cursor that
also says where to resume the event log; groups as `kinds`; Activity tab
`#/apps/<id>/activity`, `flotila activity`, `flotila open -activity`, MCP
`app_activity`; `server/activity.go`, `Activity.svelte`,
`cmd/flotila/activity.go`, docs/guide/ui.md#activity);
project dashboards (`GET/PUT/DELETE /api/projects/{p}/dashboards[/{id}]`, viewers
read, deployers save with a `version` check (409); a 12-column grid of panels
`app.Panel`: app/database/node metrics history, saved custom charts, checks,
SLOs, log counts (shared search or filters), live usage, named by environment
+ name inside the project, never a query; checked on save (422) and on read
(`problems`), node panels admins only; `GET .../{id}/panels/{panel}?range=` one
panel's data through the features' own code; 20 per project, 50 panels, 64 KiB;
in `flotila/dashboards/<project>/<id>`, export/apply `dashboards` (kind
`dashboard`, prune); `#/dashboards/<p>[/<id>]` with drag to arrange;
`app/dashboard.go`, `store/dashboards.go`, `server/dashboards.go`,
`Dashboards.svelte`, `DashboardPanel.svelte`, `lib/dashboards.js`,
docs/guide/ui.md; TV mode #873, UI only: `#/tv/<p>/<id>[?rotate=a,b&every=30s&theme=light]`
full screen without the sidebar, dark, zoom by width, clock, the project's
firing alerts worked out from `GET /api/events?type=alerts` (`alerts` = every
alert kind; alert events carry `alert`, the condition key, and `silenced`;
the newest event per key decides), reread every 30 s (10 s + a banner while unreachable), the
viewer's own session; `routes/Tv.svelte`, `lib/tv.js`,
`test/ui/tv.test.mjs`, docs/guide/ui.md#tv-mode).
`MarkersToggle.svelte`, docs/guide/ui.md); sidebar sections (Overview and Projects, then Deliver/Observe/Respond/Admin
collapsible, kept in localStorage, the open page's section expanded, one
table with the command palette in `web/src/lib/nav.js`); pages of parts not
set up left out of the sidebar only (`GET /api/system` `features`: logs,
traces, autoscaling (admins), approvals and access in projects the caller
sees; cached 15 s, fail open; `server/features.go`); `?mock&fresh` a fresh
cluster, docs/guide/ui.md).
continuous profiling (Pyroscope single binary `flotila-profiles` in
flotila-system on a static port, a Nomad service only (never the edge),
retention; while it runs deploys set `PYROSCOPE_SERVER_ADDRESS`/
`PYROSCOPE_APPLICATION_NAME` (`<app id>--<service>`, `render.ProfileName`)/
`PYROSCOPE_LABELS`, `render.ProfilingEnv`, `App.Profiling`; `GET
/api/apps/{id}/profiles[/types|/diff]` + `/api/profiles/status` through the
control plane, the selector built from the app and service (strict regexp),
type IDs checked, 32 MB/30 s limits, `FLOTILA_PROFILES`; Profiles tab with
a canvas flame graph (search, zoom, keyboard, tooltip), Compare (diff) and
a functions table; Components page install; `server/profiles.go`,
`render/profiling.go`, `deploy/jobs/profiles.nomad.hcl`, `FlameGraph.svelte`,
`Profiles.svelte`, `web/src/lib/profiles.js`, docs/guide/profiling.md).
notification message templates (a channel's `templates`: `default` or an
event kind → a text/template over a map of the event's fields (Kind,
Severity, Project, Environment, App, Name, Message, Title, Text, Link,
Time, Resolved, Rule, Icon), allow-listed functions (no range/define/
template/call/printf), printed values escaped per kind by an injected
`_esc` (Slack/Google Chat entities, Markdown + mentions for Discord/
Mattermost/Teams), 20 × 4 KiB, 8 KiB output, 200 ms, built-in text on a
failure; checked with sample events at save (422 with the line), omitted
keeps them; `POST /api/notifications/{name}/preview` renders sample data,
`send` as a test event once per channel per 10 s; Message templates in the
channel form; `server/notifytemplates.go`, `NotifyTemplates.svelte`,
docs/guide/notifications.md).
autoscaling on custom metrics (a service's `autoscale.metric`: `target` per
instance on a `query` (an app metric as a `MetricQuery` without `by`, some
service or the named one with `metrics`) or a `queue` (`addon`: a linked
redis/valkey/rabbitmq by name, `name`: key or queue); a Prometheus
target-value check `metric`, totals (queue, rate, sum) divided by the
running instances; queue depths read every 20 s by a loop under a lease
through exec (redis-cli EVAL by key type, the management API) and exported
as `flotila_autoscale_queue_depth` on `/metrics` (max over replicas, a
value dropped after 90 s); copies drop unlinked queues; `GET
/api/apps/{id}/scaling` `metric` with the current value; form section
"Custom metric target", value chip on the app page, Terraform
`autoscale.metric`; `app/scalemetric.go`, `render/scaling.go`,
`server/scalequeues.go`, `ScaleMetricFields.svelte`,
`ScaleMetricNow.svelte`, docs/guide/app-autoscaling.md).
`MarkersToggle.svelte`, docs/guide/ui.md); release pipelines (a
project's `pipeline`: 2-6 `stages` of environments, each but the last
with a `soak` (1m-30d) and conditions `allow_alerts`/`max_burn_rate`,
`apps`, `paused`; a loop every 30 s under a lease promotes an app's image
once the deployment of the running version has been healthy for the soak,
no firing alert, verification passed, SLO 1h burn under the limit, through
`promoteApps` in-process as `pipeline:<project>` (deployer: protected
environments ask for approval, freezes wait, 10 min retry after a
failure); state in `flotila/pipelines/<project>`, `pipeline_promoted`/
`pipeline_held` events, `GET /api/projects/{p}/pipeline` computed live,
Release pipeline card on the project page, `flotila pipeline status`,
Terraform `flotila_project.pipeline`; `app/pipeline.go`,
`server/pipelines.go`, `store/pipelines.go`, `ReleasePipeline.svelte`,
docs/guide/promote.md).
`MarkersToggle.svelte`, docs/guide/ui.md);
sealed env values in flotila.yaml (`sealed:v1:<base64url>`: a NaCl sealed
box to the cluster's X25519 key over `{k,p,v}` (env key, optional project,
value); keys newest first in `flotila/seal-key`, made on first use, private
halves never returned; `GET /api/seal/key`, `POST /api/seal` (UI, nothing
stored), admin `POST /api/seal/key/rotate` (old keys still open) and
`DELETE /api/seal/keys/{id}`; `openSealed` at the top of `makePlan` opens
app, service and env group values for plan/apply/GitOps, refusing another
key name or project, a note counts them; `flotila seal [-p] [-key]
[-print-key] KEY=VALUE|KEY=-`; Sealed values card in project settings;
`internal/seal`, `store/sealkeys.go`, `server/seal.go`, `cmd/flotila/seal.go`,
`SealedValues.svelte`, docs/guide/env.md).
`MarkersToggle.svelte`, docs/guide/ui.md); backup repository checks and
key rotation (repositories `primary` (nomad/jobs) and `copy`
(flotila/backup-copy): periodic `flotila-repocheck-<repo>` jobs running
`restic check --read-data-subset=N%`, weekly by default, settings and the
last 20 runs in `flotila/backup-checks/<repo>`, recorded by the
`backup-repos` loop, `backup_check_failed` alert and the `backups` health
check; `POST /api/backups/repositories/{repo}/rotate-key` (admin, the new
password answered once): a record in `flotila/backup-keys/<repo>` moved
under a lease through adding (one-shot `flotila-repokey-<repo>`, skipped
when the new password opens the repository), storing (nomad/jobs, or the
copy's settings + copying DBs' jobs re-synced), draining (restic tasks
started before the switch), removing (the old key by ID) and done, each
step safe to repeat; ACL lines for `nomad/jobs` write and the two job
prefixes; Backup repositories card on the Components page;
`store/backuprepos.go`, `render/repocheck.go`, `server/backuprepos.go`,
`BackupRepos.svelte`, docs/guide/databases.md).
`MarkersToggle.svelte`, docs/guide/ui.md); log exclusion filters (a
project's `logs.exclude`: up to 20 rules of environment/app/service/stream
+ `contains` or an RE2 `regex` (Rust-regex differences refused,
`app.ValidLogRegex`, written as a VRL `r'…'` literal with `'` as `\x27`)
+ `sample` keep 1 in N; a `filter`/`sample` transform per rule
`exclude__<project>__<id>` chained from `shape` to `logs_kept`, which the
store and the drains read, rendered with the drains into the collector's
variable only when its job file reads `logs_kept`; counters from the
transforms' discarded events as stream `exclude-metrics`; `GET/PUT
/api/projects/{p}/log-exclusions`, `POST .../preview` on the newest lines;
Exclusion filters card on the Logs page, export/apply, Terraform
`log_exclusions`; `app/logexclude.go`, `render/logexclude.go`,
`server/logexclusions.go`, `LogExclusions.svelte`, docs/guide/logs.md).
`MarkersToggle.svelte`, docs/guide/ui.md);
idle apps (`GET /api/projects/{p}/idle?days=`: per app no edge requests but
bots (access log in central logs, one query by host + one per path-only
app), no deploy (deploy records' metadata, else the job's submit time),
low CPU (p95 of the busiest 5 min <= 5% of the reservation, Prometheus);
a missing source or one covering < half the window = unknown, never idle;
monthly cost from `projectCosts`, suggestions sleep_after/pause/delete; a
project's `idle_days` (default 14, 0: no events/digest); a loop under a
lease hourly per project keeps idle apps in `flotila/idle-apps/<project>`,
`app_idle` once per window, digest section; Idle apps card on the project
page with one-click Pause, Terraform `idle_days`; `app/idle.go`,
`server/idle.go`, `store/idle.go`, `IdleApps.svelte`, docs/guide/costs.md);
managed DNS records of app domains (a project's opt-in `PUT
/api/projects/{p}/dns {manage}` (admin): A records of its apps' domains and
`redirect_from` at the addresses edge DNS has in DNS, through edge DNS's
provider and credentials; only names the project proved by TXT (sole owner,
not grandfathered, no other project's app, no wildcard/edge name, 100 max);
only records flotila created, listed in `flotila/dns-records/<project>` and
commented, a name with another A record left alone (`conflict`); a loop
under a lease every minute, rechecks every 15 min, per-name backoff, a 429
pauses the loop; deleted when unwanted on two passes (domain removed, app
purged, claim gone, opt-in off), kept while the app is in the trash;
`dns_record_failed` alert, `dns_records_changed` events, `.../dns/sync`;
DNS records section of the Domains card; `edgedns/managed.go`,
`server/manageddns.go`, `store/manageddns.go`, `ManagedDNS.svelte`,
docs/guide/domains.md).
license policy (a guardrail policy's `licenses`: `allow`/`deny` SPDX
identifiers (strict charset, `unknown` for packages without one or with a
non-SPDX text), package licenses parsed as SPDX expressions (OR any, AND
all, WITH = the license); checked against the image's SBOM only when the
image is new to the app (putApp, prepareBuild, plan); no SBOM: `missing`
warn (default)/deny/allow (a refused image queued for a scan,
`queueScan`), builds only warn; `+` = -or-later, bare GNU ids = -only
(`canonLicenseID`); violations in
policies/violations, `GET /api/apps/{id}/licenses` (+ `?format=csv` with
formula-like cells quoted), `GET /api/scans/licenses` filtered by
`identity.sees`; Licenses table on the Security page, Licenses card on
the app's Security tab, policy form fields, Terraform `policies.licenses`;
`app/license.go`, `server/licenses.go`, `AppLicenses.svelte`,
`LicenseOverview.svelte`, `web/src/lib/licenses.js`,
docs/guide/policies.md).
`server/idle.go`, `store/idle.go`, `IdleApps.svelte`, docs/guide/costs.md).
client certificates per web service (`client_auth`: mode
`require`/`verify_if_given` + 1-10 CA PEMs, CA only, not expired when
added; the site's `tls { client_auth { trust_pool inline } }`, base64 DER
in `nomad/jobs/flotila-edge/caddy/caddy` as `ca_<hash>`/`refs_<hash>`,
meta `flotila_mtls`; `X-Client-Cert-Subject|Issuer|Fingerprint` stripped
then set only for a verified certificate; services of a domain agree
(Validate, `checkRoutes`), a route that differs or lacks its CAs answers
503; refused while the edge job predates it; `client_cas` facts on GET,
CA `cert_expiring`; Edge page routes, mTLS chip, form section, Terraform
`services.client_auth`; `app/clientauth.go`, `store/clientcas.go`,
`server/clientauth.go`, `render/edgemtls_test.go`, docs/guide/edge.md).
`server/idle.go`, `store/idle.go`, `IdleApps.svelte`, docs/guide/costs.md); audit log
streaming (cluster-wide sinks for admins: syslog RFC 5424 over TLS (verified,
`ca_cert`, client certificate) or plain TCP, an S3 bucket with JSON lines
objects `<prefix>YYYY/MM/DD/HH/<first seq>.jsonl` (a retry overwrites), an
HTTP endpoint with NDJSON batches; event types filter, credentials
write-only in the variable's `secrets` item and kept on a PUT that omits
them; a cursor in `flotila/audit-stream/state/<sink>` moved by a loop under
a lease only after the sink accepted a batch (at least once), retried
forever with backoff, `audit_stream_failed` once per failure period or
when events left the log unsent (`lost`); dials refuse loopback/link-local;
lag and errors on the Events page; `GET /api/audit-stream`, `PUT/DELETE
/api/audit-stream/sinks/{name}`, `.../test`; `server/auditstream.go`,
`server/auditsinks.go`, `store/auditstream.go`, `AuditStreams.svelte`,
docs/guide/events.md); single-node bootstrap (a fresh first node without a
private address, or `--single-node`: Nomad, Consul and task ports on the
dummy interface `flotila0` `10.250.0.1/32` from the oneshot
`flotila-net.service`, `SINGLE` in node.env, no join command or autoscaling
join settings until a re-run with `--private-ip`; a preflight on fresh nodes
before Docker/Nomad/Consul: memory/CPU/disk against the jobs' resources +
the client's `reserved`, ports 80/443, DNS of `--domain` (warns), outbound
HTTPS, clock, `--preflight` alone, `--skip-preflight`; Nomad client
`reserved { cpu, memory }` sized once from the host (fresh nodes only); `CENTRAL_LOGS`/
`APP_AUTOSCALING`/`LOGS_MAX_DISK_MB` kept in node.env; a summary with URL,
sign-in, the health checks via `GET /api/health/checks` and what is still
to set up (backups, registry, alert channels); `deploy/bootstrap.sh`,
`test/bootstrap/single.sh`, docs/guide/install.md); the primary backup
repository in the API
(`GET/PUT /api/backups/repository` admin: `s3:`/`rest:` address, password
given or `generate_password` (returned once), S3 keys and region, secrets
write-only and kept by a PUT without them, a password in the URL masked;
the items of `nomad/jobs` in `flotila-system` changed check-and-set by
`store.PatchVarItems`, others kept; each save tests it in the one-shot job
`flotila-repotest` (`restic cat config`, `init` → `restic init`), POST
`.../test`, result in `flotila/backup-repo-test` reconciled by GET and the
backup-repos loop; removal 409 while backups are scheduled, 409 during a
key rotation; `backup_repository_changed` event; putDB/putApp `warnings`
"backups: no backup repository…", `/api/system` `backup_repository`, the
`backups` health check fails at once without one; System page card, admin
banner, inline form warnings; bootstrap.sh `--backup-repo`,
`--backup-password-file`, `--backup-access-key`, `--backup-secret-key-file`,
`--backup-region`, cluster settings win over `backup.env` on re-runs
(install.sh `SNAPSHOTS=1`), boxed NO BACKUPS; `server/backuprepo.go`,
`store/backuprepo.go`, `render/repocheck.go`, `BackupRepository.svelte`,
docs/guide/database-backups.md#the-backup-repository); the build registry out
of the box (bootstrap.sh: zot on the first node's private address
`<ip>:5000` in plain HTTP, `--no-registry`/`--registry`,
`--registry-address`, Docker `insecure-registries` in
`/etc/docker/daemon.json` reloaded by SIGHUP, the address in the join
bundles (`registry`), 384 MB in the preflight; install.sh
`REGISTRY_ADDRESS` writes `flotila/registry/managed` `{address, install}`,
the `ManagedRegistry` loop under a lease generates the push login
`flotila` and the read-only `flotila-pull` (the registry credentials apps
pull with; `registryAuth` gives the control plane the push one) and
registers the job once via `installComponent`; job vars `address` (static
port, node constraint), optional `domain`, `disk_mb`; zot `accessControl`
push user all, others read; public addresses refused
(`validPrivateAddr`); `buildOpts` Insecure for the address;
`/api/system` `features.builds`, the app form's alert linking to
Components, `errNoRegistry`; `server/registry_managed.go`,
`deploy/jobs/registry.nomad.hcl`, docs/guide/builds.md#the-build-registry); hardening (the control
plane refuses to start without `FLOTILA_TOKEN` unless `FLOTILA_DEV=true`,
`server.CheckStartup`, the open dev fallback needs `s.dev`; `GET/PUT
/api/hardening` admin: `root_token` full/break_glass in `flotila/hardening`
(needs an enabled admin, else 422; while one exists the root token needs
`X-Flotila-Break-Glass: <reason>` or the websocket subprotocol
`breakglass.<base64url>`, else 401 `break_glass_required`; uses are
`root_token_used` events/notifications once a minute per address and
reason per replica, the reason in the audit note; mode cached 30 s,
unread = restricted), `admin_allow` CIDRs or `private` into the edge
variable's `ADMIN_ALLOW` (409 `admin_lockout` without the caller's address
unless `confirm`), enforced by the edge template on the `flotila` route
except `adminOpenPaths`, `edge_enforces` from the edge job's template;
`hardening_changed` event; CLI `FLOTILA_BREAK_GLASS`; bootstrap.sh
`--rotate-token` (variable merged, then the node file, waits for the new
token) and `--admin-allow CIDR,...|private|off`; Hardening card on the
Users page, break-glass reason on the login form; `server/hardening.go`,
`render/edgeadmin_test.go`, `Hardening.svelte`, docs/guide/hardening.md);
first-run setup (`GET /api/login/hint` without sign-in: only `no_users`,
the login opens on the install token; `GET/PATCH /api/setup` admin: steps
admin/backups/notifications/registry/project done from the cluster each
time, skips and the checklist's dismissal check-and-set in `flotila/setup`;
`POST /api/setup/admin` creates the first admin only under a free name (409)
and the UI signs in with it; Setup page, Overview "Setup checklist" with the
health checks, empty Overview with New project / From a template / Install
the CLI, Setup in the sidebar while open; `?mock&fresh` walks the first run;
`server/setup.go`, `store/setup.go`, `Setup.svelte`, `SetupChecklist.svelte`,
`lib/setup.svelte.js`, docs/guide/getting-started.md); large
fleets (#550: `GET /api/apps|dbs|projects` in one pass: specs via
`store.GetSpecs`/`GetDBs` eight reads at a time, one job list
(`jobStubs`), one volume and node list (`readDBFacts`), the project list
from `allContents` once; the app list's `addons` links feed the
environment map; UI `inEnv` index, `lib/lists.svelte.js` (50-row pages,
debounced filters), `MoreRows.svelte`; `?mock&large` and
`test/ui/perf.mjs`; docs/guide/ui.md#large-fleets); outbound request
guard against SSRF (`internal/netguard`: a policy's dialer resolves, checks
and dials the checked address, `Control` re-checks; loopback, link-local,
cloud metadata, multicast and Nomad/Consul ports (+ `NOMAD_ADDR`/
`CONSUL_HTTP_ADDR`) always refused, private ranges by policy; clients cap
redirects at 5, no https→http, no env proxy; `ReadAll` size limit;
`netguard.Private` for admins' integrations and secret stores (channels,
SMTP, audit sinks, templates, SSO, CI issuers, git forges, registries,
s3check), opt-in classes `webhooks`/`checks`/`contacts`/`gitops`/
`log_drains` set by admins in hardening's `outbound_private`
(`flotila/outbound-policy`, cached 30 s), save-time 422s via `CheckURL`/
`checkHostPort` (also edge probes, drains, database imports); tests:
`AllowLoopbackForTests` in `netguard_hook_test.go` per package,
`strictNet(t)`, `SetLookupForTests` for rebinding; migration 3
`migrateOutbound` allows on upgrade the kinds that had private targets,
record written once even empty; `server/outbound.go`,
Hardening card, docs/guide/hardening.md#outbound-requests); node pool
policy (a guardrail policy's `node_pools`: pool names or globs, `{project}`
for the project's name, checked for every service's pool (no placement =
`default`, `prefer` = the pool and `default`), the one-off jobs' pool
`App.BatchPool` and a database's pool; global policies only may name
`projects` (`!name` excludes), `app.ForProject` filters and expands them,
each policy checked on its own so a project's cannot widen the global
ones; putApp/putDB, plan, violations, export, policy form's pool chips,
Terraform `policies.node_pools`; `app/policy.go`, `app/placement.go`,
`server/policies.go`, docs/guide/policies.md#node-pools); registry
logins per project (managed zot: `prj-<p>-push` for the project's builds,
read-only `prj-<p>-pull` copied to its apps' tasks by `projectPullItems`,
zot `accessControl` glob `<p>--**` (+ exact names of pre-ID apps) written
as item `ACCESS_CONTROL` with the htpasswd into `nomad/jobs/flotila-registry`
check-and-set, hot-reloaded by zot (`noop` templates + `restart.env`); records
with hashes in `flotila/registry/projects/<p>`, made on demand (CAS) or by
the `ManagedRegistry` loop once a minute, removed with the project; on only
while the registered job's template names `ACCESS_CONTROL`, the loop
re-registers an older job once per version and moves every pull copy on the
flip; shared `flotila` (control plane) and `flotila-pull` (scans) everywhere;
`GET /api/projects/{p}/registry`, `POST .../registry/rotate` (project admin,
`registry_credentials_rotated`), warning for another project's image,
`project_users` on `GET /api/registry`; Build registry logins card on the
project page, Project logins line on Components; `server/registry_projects.go`,
`store/registryprojects.go`, `ProjectRegistry.svelte`,
docs/guide/builds.md#logins-per-project); network isolation between
projects (opt-in `flotila/network-isolation` mode off/audit/enforce +
`trusted_jobs`; `internal/netiso` classifies jobs into `p:<project>`/
`legacy`/`platform` (flotila-system, `flotila`/`flotila-*`; builds are the
project's) and writes one gzip+base64 document of `job`/`alloc`/`chain`/
`rule` lines with `@{group}` placeholders to `flotila/cluster/netiso/rules`
(a loop every 5 s under a lease, written on a hash change); the node agent
(bootstrap.sh, `AGENT_VERSION=2`) checks every line against
`NETISO_RULE_RE` (= `netiso.RuleRe`, `deploy/netiso_test.go`), classifies
its containers by Docker labels, loads `FLOTILA-ISO` chains hooked into
`DOCKER-USER -i docker0|br-+|nomad` with one `iptables-restore --noflush`,
re-reads with a blocking query, lists containers every 2 s, reports in
`flotila/cluster/netiso/nodes/<node>` (audit counters per chain); checked
where the connection starts (cross-node sources are masqueraded); `GET/PUT
/api/cluster/network-isolation` (admin) with the dry run per project
(endpoints, nodes, cross-project links, unknown jobs, nodes not enforcing),
`network_isolation_changed`; Network isolation card on the Cluster page;
`server/netiso.go`, `store/netiso.go`, `NetworkIsolation.svelte`,
docs/guide/network-isolation.md); project settings
in sections (`#/p/<project>/settings/<section>[/<card>]`: general, domains,
env, safety, previews, cost, notify, integrations, danger; a rail, a select
on narrow screens, the bare address opens General, every card in exactly one
section of `web/src/lib/projectSettings.js`, which also gives the command
palette an item per section and card; a card with `add` is an optional feature:
shown only while in use (`used` from the project or `load` from the server),
else listed under "More features", opened by a click or a link to it, `?all`
shows every card; `routes/Project.svelte`,
docs/guide/ui.md#project-settings); page actions and keyboard shortcuts
(the command palette's group for the open app, database, environment or
project from `pageContext`: an app's rollback to the newest earlier deploy
with another image (its build for a git app, else PATCH `image`; none for
followers), redeploy, restart, pause/resume, scale, env `KEY=value` as one
PATCH, URLs, tabs, edit; a database's `flotila proxy`/`db connect` command,
SQL console, back up now; new app/database/template in an environment;
`can.*` hides what the role may not run, rollback/restart/pause confirm in
one Modal that also asks for values; `.` opens the palette with that group
alone, `g o|p|l|e|s` jump keys, `?` the list (`ShortcutHelp.svelte`), off
while typing, with modifiers or under a dialog; `lib/shortcuts.js`,
`CommandPalette.svelte`, docs/guide/ui.md#keyboard-shortcuts); app page layout (six tabs with
their pages in a second row: `Tabs.svelte` `groups`, addresses unchanged; a
new app's short form is `AppForm.svelte` `all = false`: a new setting belongs
under `{#if all}` unless every app needs it, filled from the image or `GET
/api/detect`; `QuickEdit.svelte` changes size and domains in place; #600: the Overview
starts with `AppSummary.svelte` above the banners: domains, instances per
service, the last deploy record from `GET /api/apps/{id}/deploys`, linked
databases, env key count; then services, domains, databases, notes; the
charts (performance, SLOs, history, custom metrics, right-sizing) in the
`metrics` tab `#/apps/<id>/metrics`, `flotila open -metrics`;
docs/guide/ui.md#the-app-page; the database Overview starts with
`DbSummary.svelte` (#708): connect, used by, backups from `GET
/api/addons/{id}/backups/status` (the backup job's runs, no restic,
`server/backupstatus.go`), size, version, health chips;
docs/guide/ui.md#the-database-page); the apps domain (#602:
`flotila/apps-domain` (item `domain` from bootstrap.sh `--apps-domain`
wins), `GET/PUT /api/cluster/apps-domain` admin with a DNS check of
`flotila-dns-check.<domain>` against the edge nodes' public IPs
(`s.lookupHost` in tests) and `edge_dns` adding `*.<domain>` to edge DNS's
names (Route 53's `\052` read back); web services get
`<svc->name-env-project` labels (`app.AppsDomainLabel`, cut + hash over 63,
`AppsDomainAlt` with the app's hash when taken), `"auto"` in a service's
domains resolved in putApp and plans (`resolveAutoDomains`), `GET
/api/projects/{p}/apps-domain` for the forms; names under it skip TXT
claims, must be one label, claims under it 409, uniqueness by
`checkRoutes`; template `domain` params default to it, `flotila init`
offers it, `/api/system` `apps_domain`, setup step `apps_domain`, health
check `apps_domain`, `apps_domain_changed` event; Apps domain card on the
Edge page and the Setup step, app form/template prefill;
`app/appsdomain.go`, `store/appsdomain.go`, `server/appsdomain.go`,
`AppsDomain.svelte`, docs/guide/domains.md#the-apps-domain); CLI link and browser login (#607:
`flotila link [APP] [-p -e -n]` writes `.flotila/link` {url, project,
environment, app}, found from the working directory upwards; without `-a`
commands take `FLOTILA_APP`, the link, then the single app of
`./flotila.yaml` (`implicitApp`), `flotila status` names it, `unlink`;
init adds `.flotila/` to `.gitignore` and links; `flotila login URL` without
`-token` (a terminal stdin) runs a device flow: `POST /api/cli-auth` (open,
throttled per address) {host, public_key X25519} → a user code `XXXX-XXXX`,
a device secret kept as a hash, `#/cli-auth?code=`, 10 minutes, at most
`store.CLIAuthMax`, in `flotila/cli-auth/<hash of the code>`; a browser
session (never a token) approves with lifetime (default 90d, the token
policy caps it) and scopes: an API token `cli@<host>` sealed with
`internal/seal` to the CLI's key, `cli_login` event + audit; `POST
/api/cli-auth/poll` {code, secret} hands it out once (CAS delete),
`-no-browser`; `cmd/flotila/link.go`, `store/cliauth.go`,
`server/cliauth.go`, `CliAuth.svelte`, docs/guide/cli.md); creating and linking databases from
either side (#603, UI only: AppForm's "New database" creates it with
`PUT /api/addons/{id}` before the app's PUT and turns it into an ordinary
link, a failure keeps the app unsaved; DbForm's "Link to apps" and the
database page's "Link an app" dialog read each app and send one `PATCH`
of its whole `addons` list with If-Match, variable by kind or
`<NAME>_<default>` when taken; `web/src/lib/dblinks.js`,
`LinkApps.svelte`, docs/guide/databases.md#create-and-link-in-one-go); simpler headers and inline env edits
(#606: one primary action per header (app Deploy = a build for git apps,
Redeploy = PATCH `restarted` for images, Resume while paused; environment
New app; database Back up now or Edit) and the rest in a "⋯" menu
`ActionMenu.svelte` (WAI-ARIA menu button, checked by a11y.mjs `menu-*`);
the Settings tab's Environment variables card adds, replaces and removes
one key (app or a service's) as one PATCH, values write-only,
`EnvEdit.svelte`; cards' Edit links open the form at
`#/apps/<id>/edit?section=`; an empty environment shows App/Template/
Database cards and an "Import…" menu; docs/guide/env.md#change-one-variable); UI polish (#608: `features`
`rollouts`/`watches`/`oncall`/`incidents` in `GET /api/system` from
paths alone for on-call (IDs `<project>--…`) and per-record projects of
rollouts/watches re-read only when their modify index moves
(`featureCache.recs`), nav items `empty: true` ("none yet"); the release
line inside the sidebar's bordered footer; one-line banners on the app
page that expand on click (`CompactBanner.svelte`); the template's "After
the deploy" text with the form's values or a placeholder per missing
value; Nomad words (allocation, job) replaced by "instance"/"platform
service" with the Nomad term in a tooltip; `server/features.go`,
`web/src/lib/nav.js`, docs/guide/ui.md); first app
right after the admin account (#605: setup steps in groups `start` (admin,
`first_app`: done when an app the caller sees exists, the step creates its
project, shows or sets the apps domain, then a template or New app) and
`production` (backups, notifications, registry, apps_domain); PATCH takes
the old `project` as `first_app`; `InstallRegistry.svelte` in the app
form and the registry step: `PUT /api/registry` with
`registry.<apps domain>` by default, `PUT /api/components/registry`, waits
for health ok; the Overview checklist reads "Make it production-ready"
after the first app; `server/setup.go`, `Setup.svelte`,
`SetupChecklist.svelte`, docs/guide/getting-started.md#first-run-setup);
extra ports per service (#659: a service's `extra_ports`
`[{name, port, tcp_port?, udp_port?}]`, the service needs a `port`; each a
dynamic port `x_<name>` and a Consul service `<app id>-<svc>--<name>` without
a check (tag `flotila.extra=<name>`, the edge's tags + the service's
`allow_ips` only with an edge port), referenced as
`${{app.svc--name.HOSTPORT}}` (`app.SplitExtraRef`), listed as `svc--name`
by the references API; edge ports in `EdgePorts` (one uniqueness map), the
Edge page's `extra_port`; repo config may not set their edge ports; compose
import turns other ports into `port-<n>` extra ports; `tcp_port`/`udp_port`
`"auto"` (`app.EdgePortNum`, -1) resolved by `resolveAutoPorts` in putApp and
plans to the setting's old port or the lowest free one, templates saved from
an app use it; Edge group of the service form, chips on the app page,
Terraform `services.extra_ports`; `app/extraports.go`, `server/tcp.go`,
`render/extraports_test.go`, docs/guide/edge.md#extra-ports);
shared volumes (#672: a service's volume `from` another service of the app
mounts that service's volume of the same name at its own path; both groups
claim the one host volume `single-node-multi-writer` (new volumes get both
modes, older ones are updated by `ensureMultiWriter`), same pool, no chains,
no uid; the owner keeps backups, restores (holding the sharers via
`RestoringService`), volume usage, quotas and costs (`OwnVolumes`); compose
maps a volume of several services of one app to it; Terraform
`services.volumes.from`, "Shared from" in the service form;
`app/sharedvolumes.go`, `render/sharedvolumes.go`, `server/sharedvolumes.go`,
`compose/sharedvolumes.go`, docs/guide/concepts.md#shared-volumes);
container options per service (#666: a service's or sidecar's `container`:
`user` (never root), `working_dir`, `init`, `hostname`, `shm_size_mb`
1-4096, `tmpfs` (<= 4, path + `size_mb`, a Docker tmpfs `mount`: the only
mount hostaccess_test allows), `ulimits` nofile/nproc/memlock/core as
`soft:hard`, `extra_hosts` `name:ip` (IPs only, no loopback/link-local/
metadata); the app task's `User` + driver config, not cron/release/runs;
compose maps them (tmpfs volumes too), Terraform `services.container`,
`ContainerFields.svelte` under Runtime and per sidecar, chip;
`app/container.go`, `render/container.go`, `compose/container.go`,
`lib/container.js`, docs/guide/concepts.md#container-options; hardening
(#676): `read_only` (readonly_rootfs + an automatic /tmp tmpfs,
`TmpForReadOnly`), `cap_drop` (`app.CapNames` or ALL), `no_new_privileges`
(`*bool`, nil = off: putApp/plans fill an omitted value with true for a new
service, else the stored one, `App.DefaultNoNewPrivileges`; sidecars only
when set; hostaccess allows `security_opt` only as `["no-new-privileges"]`),
compose `read_only`/`cap_drop`/`security_opt`, chips hardened/read-only);
image inspection (#681: `GET /api/images/inspect?image=&project=`
(deployer; build registry images only for a deployer of the repository's
`<project>--` prefix, `canInspect`): `registry.Client.Inspect` reads the
manifest (an index's platform: the cluster's archs, else linux/amd64) and the
config blob with the stored credentials: user, ports, volumes, entrypoint,
cmd, env names only, HEALTHCHECK, OCI labels, size; cached 5 min per tag,
24 h per digest; `hints` port/extra/udp, volumes, uid, runs_as_root, health
path from a curl/wget on localhost; the app form's "From the image" line
with Apply (fills only defaults, volumes with `seed`), `flotila image
inspect`, MCP `inspect_image`; `registry/inspect.go`,
`server/imageinspect.go`, `cmd/flotila/image.go`,
docs/guide/concepts.md#what-the-image-says);
container hardening policies (#677: a guardrail policy's `container`
`non_root`/`read_only`/`no_new_privileges`/`cap_drop_all` for every
service and sidecar; `non_root` passes with `container.user`, else reads
the image's user through `inspectImage`'s cache in putApp, plans, a build's
deploy and the violations list; an unreadable image only warns, a deny
refuses only a known root image; `app.NonRootTargets`, `app.RootUser`,
`server/policyimages.go`, policy form's Container hardening, Terraform
`policies.container`, docs/guide/policies.md#container-hardening);
security checklist per app (#678: `GET /api/apps/{id}/security` checks per
service: non-root (container.user, else the image's USER via `inspectImage`;
unreadable = warn), read_only, no_new_privileges, cap_drop ALL, secrets in
non-secret config files (`app.LooksSecret`, path and kind only), services
with domains: the security headers preset; per image: pinned by digest or
signature verified, last scan without critical/high; pass 1, warn 1/2,
fail 0 → score 0-100 + grade; safe fixes (nnp, headers preset) carry a
merge `patch` the UI/CLI send as an ordinary PATCH; `GET
/api/projects/{p}/security` apps by score, lowest first; Security tab
`AppSecurity.svelte`, Security score card in Deploy safety
`ProjectSecurity.svelte`, `flotila security [-fix] [-p]`, MCP
`app_security`; `app/security.go`, `server/security.go`,
`cmd/flotila/security.go`, docs/guide/security-checklist.md);
access review per project (#711: `GET /api/projects/{p}/access-review`
for the project's admins: a row per user (role and how: account role,
binding, team, SSO mapping), team, API token, CI trust rule, deploy hook,
pending invite and elevation, flags admin/unused_90d/never_expires/no_2fa/
broad/disabled/sso_managed/expired, `revoke` = the existing route the UI
sends for selected rows after one confirmation (offered only when the
caller may); `?format=csv` with `csvCells`; `POST .../attest` (last 20)
and `PUT .../settings {every_days}` in `flotila/access-reviews/<project>`,
`access_review_due` from the notify loop per due time + digest line;
Access review card in Deploy safety, `flotila access review [-p] [-csv]
[-flag] [-attest]`; `server/accessreview.go`, `store/accessreviews.go`,
`AccessReview.svelte`, docs/guide/access.md#access-review);
global services (#692: a service's `mode: global`, one instance per
eligible node: the app's job becomes a Nomad system job under its own ID,
so every job lookup is unchanged; all services of an app in one mode;
count > 1, autoscale, schedule, sleep_after, canary/blue-green, verify,
volumes, placement prefer/spread refused; a pause adds a constraint on
`render.NowhereNode`; a mode switch purges the old job in `registerApp`;
quotas/list/usage count ready nodes of the pool (`setGlobalNodes`);
compose `deploy.mode: global`, Terraform `services.mode`, "Run on every
node" in the form; `app/global.go`, `render/global.go`,
`server/global.go`, docs/guide/concepts.md#global-services);
browser security headers (#703: every response gets CSP, `X-Frame-Options:
DENY`, nosniff, Referrer-Policy, COOP, Permissions-Policy and HSTS over
https, set before the handler so its own `Set` wins (status pages, embed
with `framable`, badges); `uiCSP` without inline scripts (theme in
`web/public/theme.js`), `legacyCSP` for /legacy/, `pageCSP` for the small
server pages (`simplePageHeaders`); test/ui/csp.mjs reads `uiCSP` and the
UI tests fail on a `securitypolicyviolation`; `server/secheaders.go`,
docs/guide/hardening.md#browser-security-headers);
password policy (#712: `auth.CheckNewPassword` on every password set
(users, own change, invites, first admin), never at sign-in: length (policy
`min_length` 10-64 in `flotila/password-policy`), the embedded
`internal/auth/commonpw.bin` (32-bit truncated SHA-256 of SecLists' xato
list, MIT, Golomb-Rice coded, ~160 KB; `FLOTILA_GEN_COMMONPW` regenerates)
lowercased and leet-undone, a common base word with <= 6 digits/symbols
around it, repeats and keyboard/alphabet sequences, mostly the username/email/
"flotila"; `check_breached` asks HIBP's range API with the SHA-1's first 5
characters through `netguard.Public` (3 s, falls back); a password sign-in
that fails the local rules sets `User.WeakPassword` (`weak_password` on
`/api/me` and users) for the Account page's nudge; `GET/PUT
/api/password-policy`; strength meter `PasswordStrength.svelte` +
`lib/password.js` (local), Password policy card on the Users page;
`internal/auth/password.go`, `internal/auth/hibp.go`,
`server/passwordpolicy.go`, docs/guide/sign-in.md#passwords);
diagnose an app (#724: `GET /api/apps/{id}/diagnose` runs checks in
parallel, each under its own timeout (unknown on timeout or panic):
state, instances/crash loop, the last deploy via `s.progress` + explain,
health, OOM/memory, CPU throttling, edge per domain (`dnsVerdict`,
`probeDomains` or the Edge page's cert cache, running instances), 5xx/p95
against `scopeThresholds` + SLOs, linked databases, env/files/build
secrets resolving, volumes vs node disks, alerts (`alertsAbout`), scan
policy, freezes/approvals, error logs (logs scope only); pure `judge*`
functions; Diagnose tab + ⋯ menu + degraded banner + palette, Copy as
Markdown, `flotila doctor -a APP` (exit 1 on fail), MCP `diagnose_app`;
`server/diagnose.go`, `AppDiagnose.svelte`, `lib/diagnose.js`,
`cmd/flotila/doctor.go`, docs/guide/troubleshooting.md);
to do and quick fixes (`GET /api/todo`: health checks (cluster admins),
what waits (the inbox's `waiting`), add-on and template updates, right-sizing,
stale secrets as items with `level`, `link` and an optional `fix`; slow
sources read in the background, cached per replica (`todoSource`), filtered by
`identity.sees`, a size item dropped once the service changed; `quickFix`
(`patch`|`undo`) also on Diagnose checks: memory/CPU +50%, the image's only
other port, undo after a failed deploy; the UI sends it as the user;
`server/todo.go`, `server/fixes.go`, `TodoList.svelte`, `QuickFix.svelte`,
docs/guide/ui.md#to-do; moves off full (85%) or
ineligible nodes, one per node, the target checked by `planTargets`:
`server/movesuggest.go`, `#/addons/<id>?move=<node>` opens the dialog);
undo of an app's last change (#728: `GET/POST /api/apps/{id}/undo`: the
two newest deploy records, env values from the current env or the env
history matched by hash, config files by content hash, sent as a PATCH
through `gated("app.patch")` as the caller with If-Match (412 → the
deploy history); a pause/resume undone by the other; a git app's new
build refused (rollback); PUT/PATCH/pause/resume answer `etag`; toast
with Undo (`lib/undo.js`, `toast(…, action)`), "Undo last change" in the
app's ⋯ menu, `flotila undo`, MCP `undo_app`; `server/undo.go`,
docs/guide/concepts.md#undo-the-last-change);
two-person rule (#754: `flotila/admin-approval` opt-in with 2+ enabled
admins, `adminApprovalRoutes` by pattern checked in `need()` before the
handler: projects/environments deleted, purges, security policies,
hardening, backup repository/keys, user deletes, admin accounts and the
setting always; held in `flotila/admin-approvals/<id>` with the body
sealed (`internal/seal`), 202; another cluster admin approves: replayed
through the mux as them (`hookIDKey` + `adminApprovedKey`), requester
withdraws; 24 h expiry, suspended under 2 admins, root token never held
(`admin_approval_bypassed`); inbox, events, `AdminApproval.svelte` on the
Users page; `server/adminapproval.go`, `store/adminapprovals.go`,
docs/guide/hardening.md#two-person-rule);
runbooks on alerts (#757: an alert rule's `runbook`: an http(s) URL or
`notes`/`notes#<heading>` of the firing app or database, default the
alert's section of docs/guide/runbooks.md (anchors with dashes, a unit
test per kind); carried to every channel (`Runbook:` line,
`{{.Runbook}}` in templates, PagerDuty/Opsgenie/Teams/Pushover fields),
events, the inbox, incidents, the firing list, Diagnose and the database
Health card; a notes runbook without a public URL stays in the UI;
inbound alerts keep `runbook_url`; `RunbookLink.svelte` allows only
http(s) or in-app links; notes headings get anchors, `?note=` scrolls;
`server/runbooks.go`, docs/guide/runbooks.md);
high contrast and reduced motion (#758: Account → Appearance theme/contrast/
motion, `appearance` in `GET/PUT /api/me/prefs` + localStorage for the first
paint (`public/theme.js`); `.hc` tokens at AAA (7:1) in light and dark,
`prefers-contrast: more` as System; `.reduce-motion` or
`prefers-reduced-motion` turn off transitions, animations and smooth
scrolling (`smooth()`); `Announce.svelte` live region for build/rollout
status; a11y.mjs/visual.mjs themes `hc-light`/`hc-dark`;
`lib/theme.svelte.js`, `Appearance.svelte`, docs/guide/ui.md#appearance);
a Connect dialog per database (#797, UI only: postgres, mysql, mariadb,
mongodb, redis, valkey; tabs URL, the client command, JDBC, Prisma,
SQLAlchemy/Django, Node, Go, Rails from the app's credentials or a
temporary user made in the dialog (the default for non-admins), from the
machine (`flotila proxy` on 127.0.0.1) or inside the cluster; masked until
Reveal, nothing stored, forgotten on close; pure formatters in
`web/src/lib/connstrings.js` tested by `test/ui/connstrings.test.mjs`;
`DbConnect.svelte`, docs/guide/databases.md#connect-from-a-client);
the demo app (`examples/hello`, its own Go module with only pgx:
web/worker/migrate/cleanup roles, a colour per `APP_VERSION`, a Redis queue
that passes the trace on, Prometheus text and OTLP/HTTP JSON written by
hand, chaos buttons as a Redis key with a TTL; the built-in template
`hello` builds it from this repository and must match
`examples/hello/flotila.yaml` (`TestHelloMatchesExample`); *Try the demo
app* on the empty Overview and in Setup; docs/guide/tour.md); job drift
(#748: every registration of a job flotila renders (app, cron, database,
backup/WAL/drill, CrowdSec) is read back and its `jobHash` (counts, stop,
version/index fields, token left out) kept in `flotila/job-specs/<hash of
ns+job>` (last 10, `s.noteJob`); a loop under a lease each minute hashes
jobs whose JobModifyIndex moved, an unknown hash 90 s after submission is
drift with Nomad's diff (`Versions` `DiffVersion`), the token accessor and
the `job_drift` alert; hashes of another control-plane version re-hashed
from Nomad's history; `GET /api/job-drift`, `POST .../{id}/restore` (save
path) and `/accept` (reauth), health check `job_drift`, Security page card;
`server/jobdrift.go`, `store/jobdrift.go`, `JobDrift.svelte`,
docs/guide/hardening.md#jobs-changed-outside-flotila);
base image updates (#751: a git source's `base_updates` off/notify/rebuild;
builds print the Dockerfile (`render.DockerfileMark`, the static builder's
too) or a Railpack plan's images (`BaseImageMark`); the `base-updates` loop
under one lease records the newest successful build's bases
(`app.DockerfileBases`: every stage's FROM and COPY --from of an image,
global ARGs + build_args, digests from BuildKit's `FROM ...@sha256:` log
lines, else looked up) in `flotila/base-images/<app>`, every 6 h looks
each tag's digest up once for all apps (`flotila/base-checks`,
`s.baseDigest` in tests), `base_image_updated` once per set of updates,
rebuild at most daily (not paused/frozen/while building); `GET
/api/apps/{id}/base-images`, `POST .../check`; Base images card on the
Builds tab, form select, Terraform `source.base_updates`;
`app/baseimages.go`, `store/baseimages.go`, `server/baseupdates.go`,
`BaseImages.svelte`, docs/guide/builds.md#base-image-updates).
dormant accounts and unused tokens (`flotila/dormancy-policy` admin:
`users_days`/`tokens_days` 0 or 7-3650, `warn_days` 1-90 below both,
`include_managed` (SCIM or SSO without a password), exempt users/token IDs;
activity = the sign-in history's `last_ok` (kept past the 90-day entries),
any token's use, creation, or being enabled again after the loop disabled
it; a loop hourly under a lease warns first (marks in
`flotila/dormancy-state`, due >= warn + warn_days) through the notify loop
as `account_dormant`/`token_dormant` with `owner` (inbox, email, channels),
then disables (Gen++) or revokes; never the last enabled admin (the most
recently active stays), root/CI tokens, disabled users' or expired tokens;
`GET/PUT /api/dormancy/policy` (PUT in `reauthRoutes`), `GET
/api/dormancy/preview` with the form's values, Users page card, health
check `dormancy`; `server/dormancy.go`, `store/dormancy.go`,
`DormancyPolicy.svelte`, docs/guide/sign-in.md).
step-up re-authentication (#704: `reauthRoutes` in `server/reauth.go`, a
table of sensitive ServeMux patterns (tokens, 2FA/passkeys, policies,
users/teams/invites/SSO, project/environment deletes, purges, database
credentials, backup repository) checked in `need()` for browser sessions
only: 403 `reauth_required` without a sign-in or confirmation within the
session policy's `reauth_minutes` (default 10, 0 off); the session record's
`reauth_at`, cached with the record, the leader read before a refusal;
`GET/POST /api/me/reauth` (password + code or a passkey with state purpose
`reauth`), SSO `?reauth=1` (prompt=login, ForceAuthn, the same account
only); `reauth:<method>` in the sign-in history; the UI's
`ReauthDialog.svelte` retries the request once (`lib/api.js`), the mock asks
once for the first token; docs/guide/sign-in.md#step-up-re-authentication).

the deploy button (#750: `#/new?repo=<url>[&ref=][&path=]` and `GET
/api/detect` (deployer, changes nothing): flotila init's detection moved to
`internal/detect` (stack, port, database, `ConfigKind`), read through the
first GitHub App or git connection that sees the repository (the app is
created with it), else anonymously (GitHub API + `github.Raw`, other hosts
GitLab then Gitea API through `detectHTTP`, the `gitops` outbound class);
one directory listed (`github.Dir`, `Forge.Dir`), only `detect.Candidates`
+ `flotila.yaml` read, nothing run; a project file goes to plan with the
chosen project/environment put in, an app's repository config becomes
`source.config_path`; the page creates project (admin), database and app;
README badge via `docs/public/deploy.html` (asks the reader's address) and
`deploy-button.svg`; `server/detect.go`, `DeployRepo.svelte`,
`lib/deploybutton.js`, docs/guide/deploy-button.md); local runs against
an app's databases (#787: `flotila dev [-a APP] [-role] [-ttl] [-env-file]
-- CMD`: per linked postgres/mysql/mariadb database a temporary credential
(`POST /api/addons/{id}/temp-credentials`, `-reason`) and a tunnel on a free
port (`serveProxy` quiet), the link's `env`/`env_parts` pointing at
`127.0.0.1:<port>` with that user, names printed only, other kinds skipped
with a line, the app's env never fetched, `-env-file` under the links;
revoked and closed when CMD exits, its exit status passed on; "Develop
locally" hint on the app page's Databases card; `cmd/flotila/devrun.go`,
docs/guide/cli.md#running-locally-against-the-app-s-databases);
build failure explanations (#788: `GET /api/apps/{id}/builds/{build}/explain`
classifies a failed build from the tail of its log (`runLogTail`, the
build's marker lines skipped) and the build task's events by ordered regexp
rules `buildRules`: platform, git, dockerfile_missing, stack_unknown,
build_secret, disk_full, oom, push, base_image, dependencies, compile,
timeout, then events (OOM, driver failure: `start`), `lost`, `unknown` with
the last error line; `repo_config` for a refused config file; kind, summary,
hint, `docs` link, at most 20 matching lines masked (logs scope); cached per
replica per build; one line in `build_failed` notifications, a card above a
failed build's log `BuildExplain.svelte`, `flotila deploy -wait`, `flotila
builds [BUILD]`, MCP `build_explain`; `server/buildexplain.go`,
`cmd/flotila/builds.go`, docs/guide/builds.md#when-a-build-fails).
docs/guide/cli.md#running-locally-against-the-app-s-databases); show as code
(#789: `POST /api/as-code` (deployer, changes nothing) `{kind, id, spec}`:
a saved app/database/project by id (read only when the caller sees the
project) or a form's body (also env_group, alert_rule, check) → `yaml`
(the export's shape via `canonApp`/`canonDB`/`projectDoc`, wrapped in the
project's own settings so apply changes nothing else), `cli` (plan/apply,
`env set`), `curl` (PUT with `$FLOTILA_TOKEN`), `terraform` (provider
resources, HCL printed by hand); secrets never printed: env values
`${NAME}` in the file (the CLI's interpolation), null when saved or kept
(a form that omits env: the saved keys), `<set me>` in commands, sensitive
variables in Terraform, references kept; typed basic auth passwords like env values, secret
files/headers/bodies and tokens dropped (`scrubSecrets`);
`ShowAsCode.svelte` in the six forms and the app/database "⋯" menus,
`asCodeMock`; `server/ascode.go`, docs/guide/ui.md#show-as-code);
token scope right-sizing (#791: `need()` puts `identity.note` on API and CI
tokens, noting the route's `routeScopes` class and the target project
(`elsewhere`: no project and non-read or above-viewer route),
`identity.used` notes a scope a handler requires beyond the route's
(env changes, never optional log lines); kept in memory per replica
and merged check-and-set every 5 min into
`flotila/token-usage/user/<user>/<id>` or `.../ci/<project>/<rule>`
(scopes/projects with first/last), removed with the token or rule and by
an hourly sweep of orphans; `GET
/api/tokens/{id}/usage` and `usage` on token and CI rule lists: used vs
granted, `suggested_scopes`/`suggested_projects` only after 14 days of
history for a token at least 14 days old; `PATCH .../tokens/{id}`
`scopes`/`projects` only narrow (a limited token only itself), audited;
"uses 2 of 7 scopes" + Narrow to used in `TokenUsage.svelte`, `flotila
tokens usage [ID]|narrow ID`; `server/tokenusage.go`,
`store/tokenusage.go`, docs/guide/sign-in.md#right-sizing-token-scopes).
lockdown mode for incident response (#790: `POST/DELETE
/api/hardening/lockdown` cluster admin with step-up, `GET` for viewers
(reason for admins), record `flotila/lockdown` read at most 5 s old per
replica; `lockdownGate` in `need()`: writes of non-cluster-admins 423
`lockdown` except own credentials (`lockdownOwnRoutes`), non-admins'
API/CI tokens 401 unless `allow_tokens`, `lockdownSessionRoutes` (exec,
file copy, proxy, temp credentials) only for cluster admins with an
`X-Flotila-Reason`/break-glass reason (428), identities that are not a
credential (hooks, pipelines, scheduled deploys) 423; loops pause:
pipeline hold `lockdown`, GitOps status `paused`, watch rollouts and
rollout batches, finished builds' deploys wait, pushes/previews/base image rebuilds start no build (`startPushedBuild`); `scope` cluster or one
project; `revoke_sessions`/`revoke_tokens`; `lockdown_enabled`
(critical) and `lockdown_lifted` to every channel, health check
`lockdown`, red `LockdownBanner.svelte` for everyone, Lockdown card on
the Users page, SessionGate asks admins why, `flotila lockdown
on|off|status`; `server/lockdown.go`, `store/lockdown.go`,
docs/guide/hardening.md#lockdown).
secret rotation (#792: `POST /api/apps/{id}/env/rotate {keys, service?,
format?}` and `POST /api/projects/{p}/env-groups/{g}/rotate` (deployer,
`env` scope, re-auth) = PATCH `env_rotate` through the gated PATCH, so
approvals hold only key names and the values are generated at the replay,
freezes/policies apply; a new crypto/rand value of the current one's shape
(prefix like `sk_`, length, hex/HEX/digits/alnum/base64/base64url/uuid) or
`format` `<alphabet>[:<length>]`; references, external/sealed secrets, keys
and providers' credentials (without `format`) refused with the reason; one
env history version with `rotated` (`App.EnvRotated`), `secret_rotated`
event; Rotate on secret keys of the env card and the Stale secrets list,
`RotateSecret.svelte`, `flotila env rotate [-g] [-s] [-format] KEY...`;
`app/rotate.go`, `server/envrotate.go`, docs/guide/env.md#rotate-a-secret).
announcements (#794: banners in `flotila/announcements`, one CAS list of
at most 50, ended ones pruned after 7 days; `GET /api/announcements`
(viewer: active, audience everyone or `projects` the caller sees, not
dismissed; `?all=true` dismissed too, cluster admins every record),
`POST`/`DELETE` cluster admin (title, Markdown body, level
info/warning/critical, starts/ends, `dismissible`, `public` only without
projects, `notify` + `channels` dispatched whatever they subscribe to),
`POST .../{id}/dismiss` into the user prefs' `dismissed` (100, in
`lockdownOwnRoutes`), `GET /api/announcements/public` without sign-in for
the login page; `announcement_created` event; node maintenance and
upgrades' `announce` make one with `Source` ended by `endAnnouncementsFrom`;
`AnnouncementBanner.svelte` under the lockdown banner, Announcements card
on the System page, `?mock&announce`; the CLI prints active ones on
stderr when new (checked hourly, repeated daily, per server+token, stamp in the cache dir,
`FLOTILA_NO_ANNOUNCEMENTS`), `flotila announcements`;
`server/announcements.go`, `store/announcements.go`,
`cmd/flotila/announce.go`, docs/guide/ui.md#announcements).
capacity check before deploys (#793: `app.Fit` places a save's task
groups (`AppDemands`: count × GroupCPU/GroupMemoryMB, `disk_mb`, GPUs;
`DBDemands`: members + pooler) on the free resources of ready, eligible
nodes per pool, largest first, each on the node with the most free
memory, preferred pool then default; the server's snapshot (one node and
one allocation list over all namespaces, read outside the lock within
5 s, cached 30 s, re-read before a warning when older than 5 s) checks two
steps: `Peak` new instances beside the old ones (render's canary 1,
blue-green Count, none with volumes/global), then all with the job's own
allocations given back; groups with volumes stay on their nodes; asleep/
restoring/scheduled-off services ask for none; misfits are `capacity:`
warnings in putApp/putDB/plans and the dry run, a pool with an enabled
autoscaling group below max `grows` instead (an instance no bigger than
the pool's biggest node), a guardrail policy's `capacity: true` refuses
(422) only groups the change grows (`app.Grew`); `POST /api/apps/{id}/fit` for the form
(`FitCheck.svelte`, read-only allowed, not audited); `GET
/api/cluster/capacity` per pool with largest free node, 30-day trend of
`nomad_client_(un)allocated_*` by `node_pool` and `app.FullInDays`;
`capacity_low` alert (85%) and health check `capacity` skip growable
pools; Node pools card on the Cluster page (nodes, groups, `used_by`:
apps and databases per pool, `server/pooluse.go`; New instances: binpack or
spread, `PUT /api/cluster/scheduler`, a request in `flotila/cluster/scheduler`
that the first node's agent applies (`sched_step`, agent version 5),
`server/schedulermode.go`), rebalance (`GET/POST/DELETE
/api/cluster/rebalance` admin, needs `spread`: a greedy plan per pool, then
one move at a time under a lease with the old node ineligible until the new
instance is placed: redeploy (one instance), alloc stop (more), or flotila's
own sticky-disk services, only from nodes whose agent (version 6) reports
`moves_data` = the server certificate names `client.global.nomad`,
bootstrap.sh `server_cert`; `server/rebalance.go`, `store/rebalance.go`,
`Rebalance.svelte`), policy form toggle, Terraform
`policies.capacity`; `app/capacity.go`, `server/capacity.go`,
`ClusterCapacity.svelte`, docs/guide/cluster.md#capacity).
contextual help (#798: a "?" `HelpLink.svelte` beside page titles, card
headings, form sections (FormGroup `help`) and the app form's trickiest
settings opens flotila.dev in a new tab, `aria-label` "Help: <topic>";
one table `web/src/lib/help.js` of `{topic, doc: 'guide/page#anchor'}`;
the UI build (`vite.config.js` with `web/docs-index.js`) fails on a page
or anchor missing from docs/ (VitePress slugs, `{#id}`, `-1` repeats) or
a key the Svelte files use missing from the table; the command palette's Docs group
searches an index of docs/guide and docs/reference titles, headings and
first sentences built into the chunk `virtual:docs-index`, loaded on the
first open (empty without docs/; the Dockerfile copies them);
`test/ui/help.test.mjs`, docs/guide/ui.md#help-and-docs-search).
`ClusterCapacity.svelte`, docs/guide/cluster.md#capacity);
template updates (#796: a template deploy records per app
`flotila/template-origins/<app>`: ref, version, instance, non-secret params
that differ from their defaults (`RecordParams`), secret param names, and a
hash per setting as the template made it; `ExpandForUpdate` fills secret
params with a placeholder, never generated again; `desiredApp` of the
expansion vs the stored app flattened into paths (`services[web].memory_mb`,
named lists by name, entries one side lacks as one change; databases,
files, basic_auth and a git app's image skipped), each change marked
`user_changed` (kept unless chosen), `secret` (not applied), env values
hidden; `GET/POST /api/apps/{id}/template-update` applies the chosen ones
as one gated PATCH (`mergeDiff`) or with `backup` as a one-app rollout,
then the newer version is the baseline; a loop under a lease every 15 min
sets `available` for `template_update_available` and moves apps that
already have everything; `GET /api/template-updates`; banner + review
dialog on the app page, "N apps can update" in the gallery, `flotila apps
template-update [-apply]`; `server/templateupdates.go`,
`store/templateorigins.go`, `templates/update.go`, `TemplateUpdate.svelte`,
docs/guide/templates.md#update-an-app-from-its-template).
`ClusterCapacity.svelte`, docs/guide/cluster.md#capacity);
traces of the control plane itself (#799: `internal/cptrace` writes
OTLP/HTTP JSON by hand: a trace per API request from `instrument` (the
ServeMux pattern, method, status, `flotila.user_kind` from `need()`, never
who) and per loop run from `loopRun` (lease from `store.OnLease`), child
spans for Nomad calls (`server.NomadClient`: a protocol handler registered
on Nomad's `*http.Transport`, paths as `cptrace.NomadRoute` templates) and
outbound requests (`netguard.Traced`, host only); the current trace found
by context, else by goroutine (`Bind`); tail-sampled at finish
(`FLOTILA_TRACE_SAMPLE` 0.1, 5xx/loop errors/>1 s always, an admin's 4xx),
bounded queue dropped on overflow, batches every 5 s; on while the trace
collector runs (bridge address `FLOTILA_OTEL_HOST` or the default gateway)
or `FLOTILA_OTEL_ENDPOINT` (`off`); resource `flotila.component=control-plane`
hidden from non-admins by `traceScope`, `control_plane=true` filter,
`control_plane` stats in traces status; admins get `X-Flotila-Trace` and
their `traceparent` continued; the UI's errors and toasts link the trace
(`lib/tracelinks.js`); `server/cptraces.go`, `server/nomadclient.go`,
docs/guide/tracing.md#traces-of-the-control-plane).
`ClusterCapacity.svelte`, docs/guide/cluster.md#capacity);
desktop notifications (#800: the browser's Notification API, no push
service, while a flotila tab is open; opt-in `desktop` `{enabled, off}`
in `GET/PUT /api/me/prefs`, kinds build/deploy/run/approval; one leader
tab (Web Locks, else a localStorage lease) polls every 15 s, hidden too:
`/api/events?after=` for `build_*`/`deploy_*` whose user is the caller
(builds record their starter in job meta `flotila.by`, `starter(r)`,
the build events' `subject`), the inbox's waiting approvals, and watches
in localStorage (the deploy progress' "Notify me when done", runs started
in the Runs tab); a shared sent log dedupes tabs and event/watch, a
BroadcastChannel nudges; never in `?mock` unless `?mock&notify`; Account
card `DesktopNotify.svelte`; `lib/desktopnotify.js` (rules, node tests
`test/ui/desktopnotify.test.mjs`), `lib/desktopnotify.svelte.js`,
docs/guide/notifications.md#desktop-notifications).
archiving a project (#801: `POST /api/projects/{p}/archive {reason,
keep_backups}` / `.../unarchive`, project admin, re-auth; the record
`Project.Archived` first (a PUT keeps it), then every running app paused
with `Pause.Origin` `archive` + cron suspended (already paused apps: their
cron in `Archive.Cron`), databases with backups a forced final backup
(`backing_up`, stopped by the `project-archives` loop under a lease when
the run ends or after 3 h, a failure recorded) else stopped at once:
`stopArchivedDB` purges the job + backup/WAL/drill jobs, volumes/backups
kept, `keep_backups` keeps those with backups running; `archiveGate` next
to the lockdown's in need()/gate(): writes about the project 423 `archived`
except unarchive and DELETEs by its admins, cached 5 s per replica
(`projectArchive`); `lockedFor` also covers it (pipelines, GitOps applies,
watches, rollout batches, pushed builds), env schedules, previews, idle,
digests, budgets, stale secrets, uptime checks and the db loops
(`dbArchived`) skip it; unarchive starts the databases first, then resumes
pauses of origin archive; refused (409) while a database runs a restore/upgrade/update/refresh/
import/rotation (`dbBusy`, preview `blocked`), `phase: archiving` until
done (unarchive 409 unless 15 min old), unarchive clears the record CAS
first; an unchecked `store.PutProject` keeps the stored archive fields;
sessions (exec/files/proxy/temp credentials) admins only;
`project_archived`/`project_unarchived` from the
record, `GET .../archive` the state or a preview, `?archived=` on the
project list; Danger zone card `ArchiveProject.svelte`, `ArchivedBanner`,
Overview's Archived projects, `flotila projects [archive|unarchive|status]`,
Terraform `archived`; `app/archive.go`, `server/archive.go`,
docs/guide/pausing.md#archiving-a-project).
cost anomalies (#876: the cost reports loop also keeps each hourly
sample's apps and databases (monthly rate, instances) per UTC day in
`flotila/cost-series/<project>/<day>` for 16 days; hourly under its lease
`app.DetectCostAnomalies` compares the project's and each item's last 24 h
with the median of the 14 days of 24 h before (days with >= 12 samples,
>= 7 of them), a finding over 1.5× and >= `costs.anomalies.min_daily`
(default 1; `enabled` default true) more a day, cause new/instances/
resources (the project's from its top contributors); findings in
`flotila/cost-anomalies` → `cost_anomaly` alerts resolved when gone; `GET
/api/projects/{p}/cost-anomalies` judged live with a 15-day series;
Anomalies block on the Cost estimate card with settings;
`app/costanomaly.go`, `store/costseries.go`, `server/costanomalies.go`,
`CostAnomalies.svelte`, docs/guide/costs.md#cost-anomalies).
restore drills of app volume backups (#877: `backup.drill.schedule` on
backup kind volumes; a periodic job `flotila-voldrill-<app>` in
flotila-system, a group per service with own volumes, restores the
service's latest snapshot into the allocation's directory (no host volume,
only the repository's credentials) and passes when the restored files and
bytes are within 50% of `restic stats --mode restore-size`; runs recorded
by the reconcile loop in `flotila/volume-drills/<app>` like database
drills, `drill_succeeded`/`drill_failed`, the `drills` health check; `GET/POST
/api/apps/{id}/drills`, the app's Backups tab `RestoreDrills.svelte kind="apps"`,
form field, export, Terraform `backup.drill_schedule`; `app/voldrill.go`,
`render/voldrill.go`, `server/voldrills.go`,
docs/guide/volumes.md#restore-drills-of-volume-backups).
cron chains (#865: a cron entry's `after` `[{entry, on: success|failure|always}]`
of the same app, `schedule` optional with it (then a parameterized job,
`render.CronJob`, dispatched with meta `flotila_after_run`/`_entry`; with a
schedule force-run); self/unknown/cycles refused, 10 entries per chain, 5
deep, `grace` needs a schedule (`app/cronchain.go`); the cron runs loop
records upstream runs first, then per job with meta `flotila.after` marks
each new final upstream run in the downstream history's `chain`
(check-and-set before the start, at most once; `since` = the job's submit
when the spec changed, 6 h window), paused/archived/lockdown/suspended/no
image noted as `skipped` + `cron_chain_skipped` event; runs carry `after`
{entry, run}; Cron tab indents chains and links the upstream run, form
"Runs after", `flotila cron` prints it; `server/cronchain.go`,
`store/cronruns.go`, docs/guide/cron.md#chains-run-an-entry-after-another).
scheduled secret rotation (#863: a project's `secrets.auto_rotate`
rules (patterns like the secrets policy's or its own, `every_days` 1-365,
`environments`, `format`; up to 10, first match wins, `max_age_days` may
be 0 with rules); a loop every 5 min under a lease rotates keys of the
project's apps unchanged for a rule's days (the env history's key times or
the loop's last rotation) by sending POST `/api/apps/{id}/env/rotate`
in-process as `rotation:<project>` (deployer: approvals 202 settled on the
next pass, declined waits a period, freezes/lockdown/archive 423 held, other
failures retried hourly with `secret_rotation_failed` once per run of
failures); `app.RotateSkip` skips not_secret_keys and what `RotateFormat`
refuses; state per app+key in `flotila/secret-rotations/<project>`;
`secret_rotated` events `auto: true`; `GET /api/projects/{p}/secret-rotations`
preview, `next_rotation`/`rotate_skip` on env/ages and stale-secrets,
digest line, Scheduled rotation card in project settings `env`, clock
marker on env key chips, `flotila env rotate -schedule`, `secrets` in
export/apply, Terraform `secrets.auto_rotate`; `app/autorotate.go`,
`store/secretrotations.go`, `server/secretrotations.go`,
`SecretRotation.svelte`, docs/guide/env.md#scheduled-rotation).
country rules per web service (#867: a service's `geo` `allow` or
`deny` ISO 3166-1 alpha-2 codes (`app.ValidCountry`, strict, no
continents), meta `flotila_geo` "allow|deny <CC> ...", a `maxmind_geolocation`
matcher (caddy-maxmind-geolocation, edge image 2.11-7) after the IP
allowlist answering 403; the edge job's variables `geo_db_url` +
`geo_db_sha256` add a Nomad artifact `local/geo/country.mmdb` and task meta
`flotila_geo`, without which the template refuses allow lists and ignores
deny lists; `PUT /api/edge/settings` `geo_db_url`/`geo_db_sha256` downloads
and checks the file (sha256, MaxMind marker, no archives) then re-registers
the edge through `componentJob`, removal 409 while services use it;
`{"geo_db":"dbip"}` = DB-IP's newest monthly file, kept current by the loop
`GeoDB` (night, one lease; DB-IP deletes files after two months), health
check `geo_db`, `server/edgegeo_dbip.go`; install.sh's `run_kept` keeps
component settings saved in the UI over an upgrade; putApp
refuses new or changed rules without it (`edgeKnowsGeo`); Country database
card on the Edge page, form section, chips; `app/geo.go`,
`server/edgegeo.go`, `render/geo_test.go`, `EdgeGeo.svelte`,
docs/guide/edge.md#country-rules).
size presets (#834: named CPU/memory sizes in `flotila/size-presets`
(admin), `app.DefaultSizePresets` xs-xl while none is stored, per project
`allow` + own presets replacing the cluster's by name; records keep the
numbers, never a name (no migration); `GET /api/size-presets?project=`
with `monthly` from the pricing and `fits` from the quota left, `record`
for cluster admins, `PUT`/`DELETE` admin; `app.MatchPreset` (same
reservation, limit at most the preset's), `NearestPreset` for right-sizing's
`preset`/`current_preset` and the Apply dialog's "Use size"; a policy's
`sizes` (preset names, `SizeDefs` filled by `withSizeDefs`); `flotila apps
scale -size|-count|-list`, compose import `?size_presets=true` / CLI
`-size-presets` round up (`app.SnapToPresets`); `SizePresetPicker.svelte`
in the app and database forms, `SizePresets.svelte` on the Cluster page and
in project settings `cost`; `app/sizepresets.go`, `store/sizepresets.go`,
`server/sizepresets.go`, `cmd/flotila/sizes.go`, `lib/sizes.js`,
docs/guide/concepts.md#size-presets).
saved console queries (#835: `GET/POST/DELETE /api/addons/{id}/queries`:
name, description, text, `write`, `params` `:name` typed int/float/bool/
string with a default; own in `flotila/sql-queries/user/<name>` or shared
in `flotila/sql-queries/<project>` (deployer; one that writes: admin), for
the database or every one of its kind, 50 each, CAS writes; run by POST
`.../query` `{saved, params}` with the query's own write flag through the
console path (role, read-only role, session gate, audit with the name);
`queryPlaceholders` skips literals/comments/dollar quotes, `::` and
`user:42`; values parsed and printed as literals (`(-5)`, `TRUE`, postgres
`E'…'`, mysql `'…'` with `\` and `''`, redis a quoted word), never text;
a built-in read-only library per kind (`sqllibrary.go`; mysql/mariadb's
console user gets SELECT on a few performance_schema tables, never
statement texts); Saved queries sidebar + Save query dialog + Download CSV,
`flotila addon query -saved NAME -p k=v [-csv] | -list`, MCP `addon_saved_query`;
`server/sqlqueries.go`, `server/sqlparams.go`, `store/sqlqueries.go`,
`SaveQuery.svelte`, `lib/sqlqueries.js`,
docs/guide/database-insights.md#saved-queries).
approve and acknowledge from Slack (#837: a slack channel's write-only
`signing_secret` puts Block Kit Approve/Reject buttons on
`approval_requested`/`approval_partial` (`event.approval` while pending)
and Acknowledge on on-call pages to it (`event.ackable`); `POST
/hooks/slack/{channel}` (`s.open`) checks the v0 HMAC over
`v0:<ts>:<body>` with `hmac.Equal`, the timestamp within 5 min and each
signature once per replica; Slack team + user ID map to a flotila user by
a link in `flotila/slack-links/<team>-<user>`: a one-time code (10 min,
by its hash in `flotila/slack-codes/`, CAS delete, 5 wrong per Slack user
in 15 min) from `POST /api/me/slack/code` (browser sessions only, re-auth) typed as `/flotila
link CODE` (same URL as a slash command; `unlink`, `whoami`), or with
`email_match` + `bot_token` the Slack user's confirmed email equal to
exactly one enabled user's SSO email (auth.test's workspace only, users.info);
links keep the user's `Gen` (a sign-in reset ends them) and the 2FA
policy's block refuses them; the action goes through
the mux as `identityFor(u, "slack")` via `hookIDKey` (need(): roles,
lockdown pauses it, archives, audit `via slack`; approve(): never the
requester, required approvals, freezes); the result replaces the buttons
through `response_url`, only `hooks.slack.com`, refusals ephemeral;
`slack_linked`/`slack_unlinked` events, links removed with the user;
Account page Slack card, channel form Buttons section + chip; Mattermost
not yet; `server/slack.go`, `store/slacklinks.go`, `SlackLink.svelte`,
docs/guide/notifications.md#slack-buttons).
CLI self-update (#831: `flotila upgrade` (alias `self-update`) installs
`cli.recommended` of `GET /api/system` (the control plane's release, `min`
its minor's .0, absent on non-release builds; `server/cliversions.go`),
`-version V` or `-latest` (the redirect of `releases/latest`); downloads
only from GitHub over HTTPS or `-base-url`, redirects checked, sizes
capped, the tarball's SHA-256 checked against `SHA256SUMS` before
anything is written next to the binary, the new binary's `version` run
without the user's config, then a rename over the old one; `-check` exits
1 when it differs, never older without `-force`; other commands print a
notice once a day when the CLI is below `cli.min` (stamp in the cache dir,
`FLOTILA_NO_UPDATE_CHECK`); Account page's Command line box;
`cmd/flotila/upgrade.go`, docs/guide/cli.md#upgrading-the-cli).
git over SSH with per-app deploy keys (#832: `source.repo`
`git@host:org/repo.git` or `ssh://…`, `app.ParseSSHRepo` (plain
characters only, no token/connection); an ed25519 key made on the app's
save (`syncDeployKey`), the private half only in the build group's
variable `render.BuildSecretsPath` (items `ssh-key`, `ssh-known-hosts`,
`ssh-pinned`, kept by `syncBuildSecrets`), rendered as template files
`secrets/ssh/key` (uid 1000, 0600) and `known_hosts`, `GIT_SSH_COMMAND`
with `StrictHostKeyChecking=yes`; `source.known_hosts` given, else the
control plane pins the host's key at the first fetch (TOFU,
`internal/gitssh` over `optIn(outGitOps)`), a changed key fails the build
(explained as `git`); a new SSH app answers `waiting: deploy_key` instead
of building; `GET/POST /api/apps/{id}/deploy-key` (public key, host key
fingerprints, rotate/pin), `.../deploy-key/branches` via git-upload-pack's
ref advertisement; Bitbucket push webhooks (`X-Hub-Signature`); Deploy key
card on the Builds tab, form's known_hosts and branch list, `flotila apps
deploy-key [-rotate|-pin]`, Terraform `source.known_hosts` + computed
`deploy_key`; `app/gitssh.go`, `server/deploykeys.go`, `DeployKey.svelte`,
`lib/deploykeys.js`, docs/guide/builds.md#git-over-ssh).
error tracking (#824: a loop every 30 s under a lease reads the new lines of
apps from central logs (level error, stderr without a level, a trace's
indented/exception lines; `errLogFilter`, cursor + recent in
`flotila/error-tracking`, 5000 lines a run, 1 min behind), `internal/errtrack`
joins Go/Python/Node/Java/Ruby/PHP stack traces per instance within 2 s
(JSON lines' `stack`), normalizes (times, UUIDs, hex, IPs, quoted values,
numbers) and fingerprints service + exception type + top 3 frames (else type +
message, else first line); groups in `flotila/error-groups/<app>/<fp>` (CAS):
title/sample masked (`maskString`), first/last seen, hourly counts 7 days,
first deploy, status open/resolved/ignored, 50 per app (oldest last seen
evicted), dropped after 30 days unseen; a new or regressed (resolved, seen
again) group raises alert kind `error_new` once (open + new in the last day),
digest line "New errors"; `GET /api/apps/{id}/errors[/{group}]` (scope logs),
`POST .../errors/{group}` resolve/ignore/reopen (deployer); Errors tab
`AppErrors.svelte` (hidden without `features.logs` or `features.traces`),
`flotila errors`, MCP `app_errors`; `server/errors.go`, `store/errorgroups.go`,
docs/guide/logs.md#error-tracking; #888: while tracing runs the same run reads
apps' spans with an `exception` event (VictoriaTraces fields
`event:event_name:<n>`, `event:event_attr:exception.*:<n>`, first 8 events,
500 spans a run, own `trace_cursor`) into the same groups via
`errtrack.Exception` (type/message from the event, frames from the
stacktrace, OTel SDK Go frames skipped), the trace ID as the sample's;
groups' `sources` logs/traces as chips; spans naming none of the app's
services dropped (the attributes are the app's own); `server/errtraces.go`).
backup anomalies (#825: backups print restic's `--json` summary after
`render.BackupStatsMark` (`render.StatsBackup`, primary repository only);
a loop every minute under a lease records each finished run of a backup
job (status, duration from task states, size/added/files summed over the
allocations' log tails) in `flotila/backup-stats/<id>` (last 60);
`app.JudgeBackups`: the newest successful run against the median of up to
7 before it (at least 3, only runs after `reset`): `shrink_percent` (50),
`slow_factor` (3, runs under a minute never slow), `failures` in a row (3);
thresholds in the project's `backups.anomaly` with a database's
`backup.anomaly` over them (`app.EffectiveAnomaly`); restores, refreshes,
imports and volume fills reset the baseline (`resetBackupStats`);
`backup_anomaly` alert per owner and finding, `backups` health check warns;
`GET /api/{dbs,apps}/{id}/backups/stats`; Backup history card with charts
and markers + banner on the Backups tab, project settings card, DbForm
fields, flotila.yaml project `backups`, Terraform `backup.anomaly_*` and
`flotila_project.backup_anomaly`; `app/backupanomaly.go`,
`store/backupstats.go`, `server/backupstats.go`, `BackupStats.svelte`,
`BackupAnomalyPolicy.svelte`, docs/guide/database-backups.md#backup-anomalies).
domain registration expiry (#826: a loop under a lease every 10 min looks
up over RDAP (`internal/rdap`, stdlib: IANA's bootstrap file cached a day
per replica, `netguard.Public`, fake `rdaptest`) the registrable domain
(`rdap.Registrable`: a small built-in list of two-label suffixes, on a 404
one label longer, `rdap.Longer`) of every app domain/`redirect_from`,
status page domain, the apps domain and flotila's own domain
(FLOTILA_PUBLIC_URL or the flotila job's `flotila.domain` tag), daily (an
error after an hour, keeping the last answer), 30 lookups a pass; registrar,
expiry, EPP statuses, name servers in `flotila/domain-expiry/<domain, dots
as _>`, records of domains no longer served removed; TLDs without RDAP
`unknown`, never failing; `domain_expiring` once per warning day crossed
(`flotila/domain-expiry-settings` `warn_days`, default 30/14/7/1, earlier
steps kept firing until renewed) and `domain_status` for hold/redemption
statuses, per project using the domain (names under the apps domain and
flotila's own: the cluster); `GET /api/domains/expiry` (admin),
`GET /api/projects/{p}/domains/expiry` (project admin, its names only),
`POST .../refresh {domain?}`, `PUT /api/domains/expiry/settings`; health
check `domains`; Domain registrations card on the Edge page and in the
project's Domains card; `server/domainexpiry.go`, `store/domainexpiry.go`,
`DomainExpiry.svelte`, docs/guide/domains.md#registration-expiry).
impact preview before deletes (#828: `DELETE` of an app, database,
environment or project with `?dry_run=true` (in `dryRunRoutes`: not
audited, no step-up, never held by the two-person rule) answers
`dependents` found in the same project only (env/config-file references,
`depends_on`, `source.from_app` followers, linked apps, path-routing
neighbours on a shared domain, databases refreshed from it, dashboard
panels, uptime checks of its domains + status page components, scoped
alert rules, the release pipeline, GitOps in mode apply), `contents`,
`trash`/`destroyed`/`kept` (volumes, backups, pinned backups), `cost` per
month from `projectCosts`, `refused` (linked database, last environment,
non-empty project), an app's gate `approval`/`freeze`, `confirm`;
`DeleteImpact.svelte` in DangerZone and the environment/project dialogs
(a refused one cannot be confirmed), `flotila env delete` prints it and
asks (`-yes`), MCP `delete_impact`; `server/deleteimpact.go`,
`cmd/flotila/deleteimpact.go`, docs/guide/trash.md#before-you-delete-impact-preview).
change sets in the audit log (#827: `auditDiffRoutes` by ServeMux pattern
(apps, databases, projects, env groups, alert rules, users, teams, global
policies and settings records through their own GET handler minus runtime
fields) read before the handler in `need()` and again after a 2xx other
than 202 (leader reads `GetFresh`/`GetDBFresh`/...), flattened like the
deploy diff, secret paths (env, `secretPathRe`) only `(set)`/`(changed)`,
never hashes (`hideSecrets` before flattening: unnamed list items, header
values); approval replays too (`replay` finds the pattern with
`s.mux.Handler`); project-less events' changes for cluster admins only;
migration 4 (no-op) makes older replicas read-only so they never rewrite a
segment without change sets; `store.Event` `changes` + `changes_more`, capped by
`capEventChanges` so an event stays within `eventBytesMax` (a segment
under 64 KiB), omitted when empty (old hashes unchanged); `GET
/api/events?field=&name=`, export and audit streaming carry them; Events
page expandable diff + Changed setting filter, app Activity paths,
database Recent changes card, `flotila events [-diff]`;
`server/auditdiff.go`, `AuditChanges.svelte`, `RecentChanges.svelte`,
`cmd/flotila/events.go`, docs/guide/events.md#what-changed-in-each-write).
secret scanning of git builds (#829: `internal/secretscan` rules (AWS,
GCP, Azure, GitHub/GitLab, Slack, Stripe, private keys, JWT, generic
high-entropy assignments) as POSIX EREs without backslashes, `Scan` in Go
the reference and `AWK()` the same algorithm for busybox awk, both run on
the same inputs in tests (log2 by arithmetic: busybox may lack libm;
rules unrolled as regex literals behind literal `Anchors`: busybox
recompiles string regexes and its function calls are slow); the build
script's `fss` step (`render.secretScanStep`, every step checked: `set -e`
is off in a function called with `||`) after the fetch: `git grep -z -I
-l ''` text files, only those changed since `BuildOpts.ScanBase` (the
newest build's commit when its scan was clean under the same
`secretscan.ConfigHash`; none after findings or `no_cache`), > 1 MiB
skipped, ignore globs as an ERE, values only in files under `$W`, the log gets `flotila-secret: <rule> <hash16> <line> <b64 first
4 bytes> <b64 path>` + a summary line; `source.secret_scan` {mode
warn(default)/block/off, ignore globs or hashes}, block exits before
BuildKit (explain kind `secrets`); the reconciler records the newest
finished build per app in `flotila/secret-scans/<app>` (20, CAS),
`secrets_found` from the notify loop, `secrets` on the build list, `GET
/api/apps/{id}/secret-scans`, checklist `secret_scan`, guardrail policy
`secret_scan` warn|block; chip + `SecretFindings.svelte` on the Builds tab,
form fields, `flotila builds findings`, Terraform `source.secret_scan`/
`secret_scan_ignore` and `policies.secret_scan`; `app/secretscan.go`,
`server/secretscan.go`, `store/secretscans.go`, docs/guide/builds.md#secret-scanning).
watch mode for local deploys (#846: `flotila deploy -dir DIR -watch`
polls the upload's own file list (`uploadFiles`: git's view, `.dockerignore`
+ `.flotilaignore`, no `.git`) every 500 ms by size/mtime/mode
(`snapshotDir`), a round once quiet for `-debounce` (2 s, `debouncer`):
upload, `pollBuild`, `pollDeployment` on one line; rounds synchronous, so
the newest state wins; build/deploy failures, 413 and 423 wait for the
next change, no answer/408/429/5xx retried after 10 s, other refusals and
a 202 held for approval end it; `.flotilaignore` read apart from
`.dockerignore` (its `!` never re-includes); protected environments and image
apps refused up front (`watchCheck`); Ctrl-C after the round, twice quits;
`-once-healthy`; hints on the Builds tab and the upload app form;
`cmd/flotila/watch.go`, docs/guide/cli.md#watch-mode);
CLI overviews (#906: `flotila deploys|domains|alerts|incidents
[ack|resolve ID]|costs|metrics`, existing endpoints as tables, `-json` the
API's fields; `domains` joins `/api/apps` with the admin-only edge
certificates; text from users printed through `plain` (no control
characters), sparklines on a terminal only; `cmd/flotila/overview.go`,
docs/guide/cli.md#overviews);
installable UI (#833: `web/public/manifest.webmanifest` (standalone, start
`/#/`, icons 192/512/maskable + apple-touch from the logo in
`web/public/icons/`, light/dark `theme-color` metas); the service worker
`web/sw.js` written by the build's `flotila-sw` plugin to `dist/sw.js` with
`self.FLOTILA_BUILD = {version, assets}` (hashed `/assets/` files, the mock
chunk left out): caches the shell only (credentials omitted), exact paths,
cache first; navigations to `/` network first with `/offline.html` when it
fails; every other path (API, websockets, hooks, status pages, `/legacy/`)
never `respondWith`; a new release's worker waits until the toast's
"Reload to update" (`skip-waiting` message, reload on controllerchange),
update check every 30 min; not registered in `?mock`/dev; `distHandler`
serves `/sw.js` no-cache with `Service-Worker-Allowed: /` and the manifest
as `application/manifest+json`, a binary without the build serves a worker
that unregisters itself; Account → Install as an app (`beforeinstallprompt`
or per-browser steps, `lib/pwa.js` `installHint`); phone layouts of the
incident header, On-call rows and approval buttons; `lib/pwa.svelte.js`,
`InstallApp.svelte`, `server/fs.go`, `test/ui/pwa.test.mjs` (rules, manifest)
and `test/ui/pwa.mjs` (headless Chrome: registers, cache, update, offline),
docs/guide/ui.md#install-as-an-app).
share links (#836: `POST /api/shares` (deployer of the project, `needAny`,
scope `logs`) snapshots a log search (`query` = the search's filters, the
share's project forced, apps scope, <= 1000 lines), a trace (spans of the
share's project only, `maskSpan`), a deploy diff or an error group by
running the live handlers in-process as the caller (`shareCall`:
searchLogs, getTrace, deployDiff, getAppError), never client content;
alloc/node dropped, texts masked again with `maskString`, a deploy diff's
secret-looking values blanked (`scrubDeployChanges`); 423 under a lockdown
of the project or an archive (cluster admins excepted); JSON gzip'd +
base64 in 48 KiB chunks `flotila/share-data/<hash>/<n>` (512 KiB, logs/spans
halved to fit, `truncated`; 200 links and 256 chunks per project; not in
`statePaths` backups), record `flotila/shares/<sha256 of token>`
(token `fsh_<40 hex>` shown once), 1h-7d, `members_only` default; public
only while `flotila/hardening` item `public_shares` (cached 30 s, root_token
now patched, not overwritten) is on, else 422 `public_shares_off`, and off
again = sign-in again; `GET /s/{token}` through `s.open`: an html/template
page under `pageCSP`, no-referrer, no-store; members = session/token with
viewer in the project, else redirect `/?next=/s/<token>` (App.svelte
allows it), others (2FA-blocked sessions, tokens a lockdown refuses) 404
like revoked; views counted in memory, written CAS at most once a minute
per replica (`countShareView`, flushed by the loop); revoke open in a
lockdown (`lockdownOwnRoutes`); `GET /api/shares`
own, `GET /api/projects/{p}/shares` admin, `DELETE /api/shares/{id}` maker
or project admin; `share_created`/`share_revoked`; purge loop `shares`
under a lease every 10 min (expired + orphaned data); removed with the
project or app; Share buttons on Logs, a trace, Deploys and Errors
(`ShareButton.svelte`), `ShareLinks.svelte` on Account and project
settings `notify`, Hardening toggle, `flotila share logs|trace|deploy|
error|list|revoke`; `store/shares.go`, `server/shares.go`,
`cmd/flotila/share.go`, docs/guide/ui.md#share-links,
docs/guide/hardening.md#share-links).
comment threads (#838: `GET/POST /api/comments/{kind}/{id}`, `PATCH/DELETE
.../{comment}`; kind deploy (`<app>:<seq>`), build (`<app>:<build>`),
approval, incident; need() resolves the target's project in
`targetProject` (`commentProject`), its viewers read and write, authors
edit, project admins delete (a stub stays); Markdown up to 2 KiB, 20
mentions, 200 a thread in pages of 4 comments
`flotila/comments/<kind>/<target>/p<n>` written check-and-set, removed with
the app (`DeleteDeploys`), a pruned deploy record, an approval or an
incident; `@user`/`@team` mentions → `comment_mention` to each named user
who sees the project through `notifyUser` as the event's owner (personal
preferences' via, else email, quiet hours) + inbox, never channels;
`comment_added` events; an incident's thread lists its timeline notes
(source `timeline`, the notes API unchanged) and the Incident page shows
them there; `CommentThread.svelte` in the Deploys tab, under a build's log,
on Approvals and the Incident page, `flotila comment`; `server/comments.go`,
`store/comments.go`, `cmd/flotila/comment.go`, docs/guide/ui.md#comments);
rollback on alerts after a deploy (#864: a service's `verify.alerts`
`{window 1m-2h (10m), kinds (kinds or rule names; default error_rate,
latency_high, crash_loop, service_down), action rollback|notify}`, a
`verify` without `path` makes no requests; the verify loop reads the notify
state each step and `verifyAlertHit` over `alertsAbout` takes a firing,
unsilenced alert about the app or the service whose `Since` is after the
deployment turned healthy (`rec.Since`, not the rollout's) and not after
the window's end, then `verifyRollback`
like a failed check; `Verification.Alert`, per service `alerts`/
`alerts_until`/`requests`; `deploy_rolled_back` event (default, mine,
activity, markers, DORA failure), progress "watching alerts for 10m",
`flotila deploy -wait` `Verify:` line, explain kinds `verify`/
`verify_alert`; form "Watch alerts after the deploy", Verification card
chips, Terraform `services.verify.alerts`; `app/verify.go`,
`server/verify.go`, docs/guide/verification.md#roll-back-when-alerts-fire);
HTTP cache at the edge per web service (#866: a service's `cache`
`{enabled, ttl 1s-7d default 5m, exclude}`; the Souin `cache-handler` +
otter storage in the edge image (`2.11-6`), a global `cache` block only
while a service has one, the store sized by the edge job's `cache_mb` × 8
entries of at most 128 KiB (`max_cacheable_body_bytes`), task memory
256 + `cache_mb`; meta `flotila_cache` "<ttl> <version>" +
`flotila_cache_exclude`, the version a digest of the rendered job without
counts (`render.stampCache`) in the key template, so each deploy starts
empty (no purge API); in the route after redirects, before rewrites: only
GET/HEAD without Cookie/Authorization/Range/Upgrade/event-stream outside
excluded paths, not during a canary or without a healthy instance;
Set-Cookie responses marked `Souin-Cache-Control: private, no-store`
inside the cache, `X-Flotila-Cache` HIT/MISS/BYPASS from `Cache-Status`
by `header { match }`, the app's own dropped; putApp refuses turning it on
while the edge job's template lacks `flotila_cache` (`edgeTemplateHas`);
Edge page route chip, app chip, form section; `app/cache.go`,
`render/cache.go`, `server/edgecache.go`, `render/cache_test.go`,
docs/guide/edge.md#http-cache).
`store/comments.go`, `cmd/flotila/comment.go`, docs/guide/ui.md#comments).
postgres missing index advice (#871: `GET
/api/addons/{id}/insights/indexes/advice` deployer: setup as the superuser
(console role + `pg_read_all_stats`), then one psql exec as `consoleRole`
read-only: a DO block EXPLAINs (VERBOSE, `GENERIC_PLAN` on 16+, never
ANALYZE) the 15 heaviest SELECT/WITH `pg_stat_statements` entries into the
transaction-local setting `flotila.advice`, plus table scan stats and valid
btree key columns; `app.AdviseIndexes` finds filtered Seq Scans
(`FilterColumns`: equality, then one range, top-level OR skipped), skips
tables < 1000 rows or scans over a fifth of the table and candidates an
index starts with; suggestions with `CREATE INDEX CONCURRENTLY IF NOT
EXISTS`, nothing applied; Index advice card under Insights; fixtures in
`internal/app/testdata/explain`; `app/indexadvice.go`,
`server/indexadvice.go`, `IndexAdvice.svelte`,
docs/guide/database-insights.md#index-advice).
env schema per app (#872: an app's `env_schema` KEY → `{required, type
string|int|bool|url|email|enum|regexp, enum, pattern (RE2, whole value),
description}`, at most 200; every save (putApp, so PATCH, env set, apply)
checks it against the app's env, service env, env groups and link keys
(`app.EnvSources`; references/sealed values, links and secrets by
`IsSecretEnv` presence only, so no value can be guessed; omitted in a PUT
= kept, a token needs the `env` scope to change it):
invalid values are `warnings` (key + problem + where, never the value),
a required key the save leaves missing that the stored app did not miss
is 422 (no force flag); plans show them as the change's policy deny/warn;
GET app `env_schema_problems`, a box on the Environment variables card,
the form's Env schema rows (`EnvSchemaEditor.svelte`, `lib/envschema.js`);
export/apply `env_schema`, template updates skip it; `app/envschema.go`,
`server/envschema.go`, docs/guide/env.md#env-schema).
release notes per deploy (#874: `GET/PUT /api/apps/{id}/deploys/{seq}/notes`:
Markdown generated on read from the commits since the deploy before
(`commitsBetween`) grouped by conventional commit type Features/Fixes/Other
with authors, plus the deploy diff's settings in plain words (paths, list
items added/removed, env keys by name, never values); a deployer's own text
(8 KiB) in `flotila/release-notes/<app>/<seq>`, removed with the deploy
record, empty = generated again; Release notes in an expanded row of the
Deploys tab; `server/releasenotes.go`, `store/releasenotes.go`,
`ReleaseNotes.svelte`, docs/guide/concepts.md#release-notes).
CLI records (#904: `flotila apps|addon|projects list|create|edit|delete`,
no server code: the record's entry of `GET .../export?format=json` as YAML
in `$EDITOR` (0600 temp file, env values null), saved as a plan + apply of
a file naming only it, a plan touching anything else refused, `If-Match`
with the plan's ETag, the export re-read after the plan to catch changes
made meanwhile, reopened with the error on top; fields taken out that the
server would keep are sent cleared (`clearedValues`); a project through its
PUT; `addon create -link`; `cmd/flotila/records.go`,
docs/guide/cli.md#create-edit-and-delete).
CLI output for scripts (#905: every command takes `-json` through
`jsonFlag` or is in the `noJSON` list of completion_test.go; one document
on stdout, `c.printAnswer()` passes the API's answer through, text goes
through `say`/`sayf` (stderr with -json); errors carry the exit code:
`usagef` 2, `approvalError` (a held 202, made in `doHeader`) 3,
`exitCode(n)`, mapped only in `exitStatus`; `cmd/flotila/output.go`,
docs/guide/cli.md#scripts).
CLI help (#917: the table `commands` in `cmd/flotila/commands.go` is the one
source of `flotila help`, `help COMMAND`, `COMMAND -h` and completion: a new
command needs its `line`, `usage`, flags and a place in `helpGroups`; flag
descriptions come from the command's own FlagSet, asked for with -h; a mistake
returns `usagef`/`errArgs` and `cli` adds the usage line; `cmd/flotila/help.go`,
docs/guide/cli.md#help).
CLI rollback (#919: `client.rollbackTarget` for `flotila rollback` and the
terminal UI: a git app's previous build, else the image of the newest earlier
deploy with another one as a PATCH of `image`; `cmd/flotila/rollback.go`).
Terminal UI (#907: `flotila ui [-p] [-e]`, Bubble Tea v2 in
`internal/tui`: a model over the small `tui.Client`, implemented on the
CLI's client in `cmd/flotila/ui.go` (`client.ctx` ends its requests and
polls); an action's `Target` is fixed when its key is pressed, a selected
row that a refresh removes leaves nothing selected; everything from the
server goes through `clean` before it is drawn; frames in
`internal/tui/testdata`, `go test ./internal/tui -update`;
docs/guide/cli.md#terminal-ui).

moving a database (#977: `POST /api/addons/{id}/move` admin: `{pool}`,
`{node}` (one server) or `{member,node}`; postgres, mysql, mariadb,
mongodb. The record's `move` (`app.DBMove`, history `moves`), a loop every
5 s under a lease: backup, a temporary replica for one server (two for
MongoDB), then per member, the primary last after a promote: held (group
count 0), volume deleted and created on the target, released, copied;
`planTargets`/`planMove` are pure. While `Move.Between()` the job runs in
pool `all` (members follow their volumes); `job_pools` keeps the job meta
so HA members do not all restart; `moveGate` in `need()` answers 409 to
other changes; `store.UpdateDB` is check-and-set; a failure is undone
before the first volume goes, else `stopped` and continued by another
POST; Move… in the database's ⋯ menu and `DbMove.svelte`, `flotila addon
move`, `db_moved`/`db_move_failed`; `app/dbmove.go`, `server/dbmove.go`,
docs/guide/placement.md#move-a-database).

shared storage, preview (#995: JuiceFS volumes not tied to a node: S3 +
metadata in a Postgres pair outside Nomad under Patroni; `internal/sharedfs`
holder records, roles per attachment and the fence, `flotila storage-node`
the daemon that mounts, `flotila storage-csi` the CSI plugin's proxy (job
`flotila-storage-csi`, `render/sharedstorage.go`); `GET/PUT/DELETE
/api/shared-storage`, `POST .../volumes/{name}/detach` admin; settings and
secrets in `flotila/shared-storage`, a node's sign-in in
`flotila/cluster/storage/nodes/<id>` (written not ready, then the role, then
ready); grants every second on every replica without a lease (check-and-set;
only from a node Nomad calls down), a 30 s sync under one; health check
`shared_storage`; the bucket and keys fixed while volumes exist; `managed`:
flotila makes the CA, certificates and passwords and installs up to 3
database servers (`POST/DELETE .../servers[/{name}]`, `POST .../backup`)
with `deploy/storage-server.sh` (updates of their packages one server at a time,
`POST .../update`, `update_id` per server, `SharedStorage.Update` stepped by
`nextStorageUpdate`, the primary last after a switch, `server/storageupdate.go`;
install and agent in one; settings from
`flotila/cluster/storage/servers/<name>`, reports in
`flotila/cluster/storage/reports/`, `setup` separates setups, names never
reused); the node agent's `storage_step` (`AGENT_VERSION=4`) installs JuiceFS
and the daemon with `flotila-storage.socket`; the daemon's Postgres proxy
turns a lost primary into JuiceFS' "bad connection" unless a COMMIT is under
way (`sharedfs/proxy.go`); page `#/storage` `routes/Storage.svelte` (mock
`?mock&nostorage`); app volumes: a volume's `storage` `shared`/`node` (stored
"" = node, one kind per service, default shared for a new service while
`sharedUsable`, `features.shared_storage`), CSI volume `App.VolumeName` in
`default` + `flotila-shared-<external>` in `flotila-system` for backup/
restore/move jobs, apps see the subdirectory `data`, read-only role
`<vol>.ro` beside the holder, a changed `storage` in a save is 422, `POST
/api/apps/{id}/volumes/move` (`App.VolumeMove`, job `flotila-volmove-<app>`,
stepped by the reconciler, `empty`/`replace` admin, `flotila apps
move-volumes`, `VolumeMove.svelte`, `volume_moved`/`volume_move_failed`),
`size_gb` (shared only: `Store.Limit` writes JuiceFS' `Capacity` in the 30 s
sync), `read_only` on any volume (the app task's mount only), several
instances (a service's `concurrent_volumes`, all its volumes on shared storage:
`Service.OneWriter`, count/autoscale/canary/schedules as without volumes; the
database's `volumes.many` one way, a row per node in `holders`, `wants` the
asking ones, `Store.Several` asked at each grant, a lost node fenced before a
neighbour is granted; `sharedfs/many.go`, *Allow and scale to 2* in
`Scale.svelte`, `detach?node=ID`; `sharedfs/juicefs_test.go` by hand),
monitoring (`storagemonitor.go`: `sharedView`'s fail/warn take a key, "" = a
state of the setup, else an alert `storage_down`/`storage_degraded` per problem;
the probe of a commit and the bucket every 25 s; the lease holder exports
`flotila_shared_storage_*`, `GET /api/shared-storage/metrics`, Monitoring on the
page), files purged an hour after the delete, `DELETE .../volumes/{name}` for one no
app has; `app/volumestorage.go`, `render/sharedvolume.go`,
`server/volumemove.go`; the files copied hourly to the backup bucket (`backup.files`, job
`flotila-storage-copy` = rclone sync into `<path>-files/<setup>/current`, what
leaves the bucket 35 days in `deleted/<day>`), `POST .../copy[/restore]` (no copy
during a restore or after a failed one), record `flotila/shared-storage-copy`,
`server/storagecopy.go`, `render/storagecopy.go`; metadata restore (`POST
/api/shared-storage/restore {time}`: a new `Setup` whose servers' documents
carry `restore_from`/`restore_time`, old data put aside, Patroni's bootstrap
method runs `storage-restore`, nobody signs in and the database's comment is
`restored <setup>` until `sharedfs.Store.Restored` ended all holders; then
nodes, missing files (`FilesSetup` keeps the copy's name) and the apps'
restart; `Used` = the setup's database was made, an empty one after that is
`ErrEmpty`; `server/storagerestore.go`, `sharedfs/restored.go`,
`test/bootstrap/storage.sh`); opt-in `replace`: a
lost server of a pair, made in a cloud account, is replaced after 15 min, at most
one an hour, claimed in the record's `replaced` first (`storagereplace.go`); new
keys of the same bucket written into each volume's JuiceFS format, which mounts
reload (`sharedfs/keys.go`); not yet: another bucket while there are volumes;
a database server either on a given address (the command) or made in a cloud
account (`POST .../servers {cloud, location, type}`, `GET
.../clouds/{name}` the offer: the network holding the cluster's servers,
sizes >= 2 CPU/4 GB, label `flotila-storage`, join command as user data,
`StorageHost.Machine`, deleted only while its database never reported;
`server/storagecloud.go`, `autoscale/private.go`,
`CloudMachine.svelte`, the UI creates the pair with two calls, Hetzner
placement group `flotila-storage` (spread)); `backup.repository`: the bucket
and keys of the cluster's backup repository, copied into the record and
followed by the sync (`server/storagerepo.go`); the app list's services have
`node_volumes`/`moving` for the page's *Move here* (`VolumeMoveDialog.svelte`);
`POST .../servers/{name}/primary` hands over to the synchronous standby
(Patroni's `/switchover` with a one-off client certificate,
`sharedfs.Primary.SwitchTo`); `flotila storage`
(`cmd/flotila/sharedstorage.go`);
`test/bootstrap/storage.sh` runs the command on
a bare machine;
`server/sharedstorage.go`, `server/storageservers.go`,
`store/sharedstorage.go`, tests need `FLOTILA_TEST_POSTGRES`,
docs/guide/shared-storage.md).

build pool and queue (#1057: `GET/PUT /api/cluster/builds` admin `{pool,
max_running}` in `flotila/build-settings`, a project's `builds.pool` over it
(checked by `node_pools` policies, the cluster's is not), `BuildOpts.Pool` →
the job's `NodePool` + meta `flotila.pool`; `submitBuild` registers at once, or with a
limit or without a ready node keeps the rendered job gzip'd in
`flotila/build-queue/<app>` (one per app, a newer one replaces it, `Since`
kept, not in state backups), started oldest first by `runBuildQueue` (after
each submit and every 10 s, one lease), sizes the job and renews the git token then;
`waits` is the reason in `queuedView`; `buildsWaitingForNode` adds to a group's
blocked count; `app/buildpool.go`, `store/buildqueue.go`,
`server/buildqueue.go`, `ProjectBuildPool.svelte`,
docs/guide/placement.md#a-pool-for-builds, docs/guide/builds.md#builds-at-once).

What is planned next: the open GitHub issues.

## Build and test

```sh
go build ./... && go vet ./... && go vet -tags integration ./...
go test -race ./...                       # unit tests
test/integration/run.sh                   # API end to end on real Nomad+Consul+Docker (~1.5 min)
KEEP=1 test/integration/run.sh            # leave the agents running
(cd web && npm ci && npm run build)       # UI -> internal/server/ui/dist (gitignored)
node test/ui/first-run.mjs                # a new user's first 15 minutes in headless Chrome on ?mock&fresh
(cd web && npm run visual)                # screenshots of ?mock vs test/ui/visual/baseline (--update rewrites them)
(cd web && npm run demo-site) && node test/ui/demo.mjs   # the public demo flotila.dev/demo/ (lib/demo.js isDemo, DemoBar.svelte, vite.site.config.js; published by pages.yml)
node test/ui/a11y.mjs                     # accessibility of ?mock (names, roles, contrast, keyboard, dialogs; allow-list test/ui/a11y-allow.json)
node test/ui/keep.mjs                     # forms keep what is typed while the page polls (fill forms with lib/follow.svelte.js)
node test/ui/narrow.mjs                   # the main pages at 360 px (--width): fails on sideways scroll, dialogs fill the screen
(cd terraform-provider-flotila && go vet ./... && go build ./...)
(cd docs && npm ci && npm run build)      # docs site; fails on dead links
docker build --build-arg VERSION=dev -t flotila:dev .
```

- `test/integration/up.sh` starts dev agents on **Nomad 34646, Consul 18500**
  (state in `test/integration/.run`, removed by `down.sh`). The test is
  `internal/server/integration_test.go` (build tag `integration`): one
  ordered `TestIntegration` with subtests that build on each other.
  New features should add a subtest there. CI runs it in four parts on
  separate agents (`FLOTILA_IT_PART=1/4`..`4/4`; `itSplits` are the first
  steps of parts 2-4, `itAlways` the setup steps every part runs): a subtest
  after a split must not need what an earlier non-setup subtest of another
  part made. New steps are appended at the end (the last part); a
  self-contained one goes into `itMove` with a shorter part: compare the
  parts' `--- PASS` times in the last CI run. Each part must stay well under
  run.sh's 28-minute go test timeout. Without `FLOTILA_IT_PART` every step
  runs (about 50 minutes).
- CI (`.github/workflows/ci.yml`): gofmt, vet, unit tests, provider build,
  UI build, integration test (Nomad/Consul from releases.hashicorp.com,
  checksum-verified, the versions pinned in `deploy/bootstrap.sh`), Docker image, shellcheck of `deploy/*.sh`. Keep it
  green. `release.yml` publishes images and binaries on `v*` tags.
- Fuzz targets (`func FuzzX` in `*_test.go` next to the parsers: yamlx,
  dotenv, compose, dockerrun, tarsafe, paasimport, k8simport, app (SPDX, cron, log regex), seal,
  cosign, sigstore, server (templates, escapers, log filter, tar upload,
  Markdown, SQL parameters)): seeds run in `go test ./...`; explore one at a time with
  `go test -run='^$' -fuzz='^FuzzX$' -fuzztime=60s ./internal/pkg`, then
  `go clean -fuzzcache`; a crasher found goes into `testdata/fuzz/FuzzX/`
  with the fix (CONTRIBUTING.md).
- `test/bootstrap/up.sh`: bare systemd "VPS" containers on `10.88.0.0/24`
  that `deploy/bootstrap.sh` turns into a cluster (images from a local
  registry, no release needed). Use it after changing bootstrap.sh.
  End to end without unit tests behind them: `single.sh` (one node) and
  `fresh.sh` (three servers: registry, an uploaded build on every node,
  backups, `--rotate-token`), `dr.sh` (disaster recovery) and
  `upgrade-release.sh` (release -> release -> checkout under a request
  probe; `RELEASE=x.y.z up.sh` builds with a release's bootstrap.sh);
  `LOGS_MAX_DISK_MB=1000` on a small disk.
- HA cluster for failure scenarios: `test/ha/up.sh` (Nomad API on host port
  24646, edge https on 28443/29443, `admin.localhost`, install token
  `hatoken`, ACL bootstrap token in `test/ha/.bootstrap.json`). To try a new
  control-plane build there: build the image, `docker save | docker exec -i
  nX docker load` on n1..n3, then `nomad job run -var image=… deploy/jobs/flotila.nomad.hcl`.
- On macOS: Nomad -dev reports
  almost no CPU (set `client.cpu_total_compute`), and Docker Desktop sees new
  bind-mount folders with a delay (up.sh pre-mounts the volumes dir).

## Rules that are easy to break

- **Migrations are append-only** (`internal/server/migrate.go`). Changing
  the stored format means a new migration (idempotent, may run again after a
  crash) and bumping nothing else: `SchemaVersion = len(migrations)`.
  Readers should still tolerate old records (`Normalize`).
- **Writes go through `need(...)`** so the read-only guard, roles, project
  scope and audit apply. New background loops must start with
  `if s.writable() != nil { return }`.
- **Nomad variable paths**: `[a-zA-Z0-9-_~/]`, max 128 chars. No dots.
- **Never pass `store.Stale` to `PrefixList`** (it mutates the options).
- **Remove jobs with `s.purgeJob`**, not `Deregister(id, true, …)`: purging
  a job while its plan is applied crashed Nomad 1.11 servers.
- **Rollout success = the deployment of exactly the job version the change
  produced**: Nomad's auto-revert creates a newer version that can succeed.
- **YAML is parsed as 1.2** (`internal/yamlx`), never via sigs.k8s.io/yaml
  for input; YAML is written by `yamlx.FromJSON` (every string reads back).
- **Env names**: `^[A-Za-z_][A-Za-z0-9_]{0,63}$` (lowercase allowed: Ghost).
- **Edge image version**: any change under `deploy/caddy/` needs a new
  `deploy/caddy/VERSION` (CI fails otherwise); `edge.yml` publishes it on
  main, releases of flotila do not build Caddy.
- **No host access from user input in rendered jobs**: no privileged,
  capabilities, devices, host namespaces or absolute bind mounts;
  `internal/render/hostaccess_test.go` walks every job kind, a platform
  exception goes into its allow list with a reason. Never give the control
  plane write, exec or variables in `flotila-ops`. Nodes refuse Docker
  bind mounts of host paths (bootstrap.sh, unless `--host-binds`): what a
  platform job needs from the host comes as a Nomad host volume named in
  `deploy/acl/flotila-cp.hcl` (aliases of the `flotila-alias` plugin,
  `flotila-docker`; `render/volumealias.go`), with a bind fallback only for
  nodes not set up again (#589, docs/guide/hardening.md#bind-mounts).
- **Host volumes** are created with the `mkdir` plugin on the node with the
  most free CPU/memory (`roomiestNode`), and the job follows its volume.
- **Health checks** send `X-Forwarded-Proto: https` (apps that redirect to
  https would otherwise fail them).
- **Terraform provider docs are generated**: after changing a schema
  description, `examples/` or `templates/`, run `go generate ./...` in
  `terraform-provider-flotila` (CI checks `docs/`).
- The UI build (`dist`) is gitignored; the Dockerfile builds it. A binary
  built without it serves the legacy single-file UI.
- UI work: `web/NAVRH.md` describes the UI design and its state.
  Loading, empty and error states use `Skeleton`, `EmptyState` and
  `ErrorState` (+ `lib/errors.js`); `?mock&fail=<regex>:<status>` and
  `?mock&slow=<ms>` show them (docs/guide/ui.md).
