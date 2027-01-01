# Trash

Deleting an app or a database does not remove it at once: it goes to its
project's trash and stays there for the project's `trash_days` (default
7). While it is in the trash it can be restored as it was; when the days
run out it is purged, the way a delete removed it before.

```
DELETE /api/apps/shop--staging--web                      # to the trash
GET    /api/projects/shop/trash                          # what is in it
POST   /api/projects/shop/trash/shop--staging--web/restore
DELETE /api/projects/shop/trash/shop--staging--web       # purge now
```

Or **Project settings → Danger zone** in the UI (right after a delete
also **Undo** in its message), and
`flotila trash [list] PROJECT`, `flotila trash restore PROJECT/ENV/NAME`,
`flotila trash purge PROJECT/ENV/NAME [-data]` on the
[command line](/guide/cli).

## An app's add-ons

Deleting an app keeps its add-ons: they hold the data and other apps may
use them. When no other app does, the delete dialog lists them with
**Also delete its add-ons** (the project's admins; `flotila apps delete
APP -addons`). They go to the trash after the app, and **Undo** brings
them all back. Left alone they keep running and keep their reservation;
delete one later on its own page.

## Before you delete: impact preview

Every delete can say first what it would break. `?dry_run=true` on the
delete of an app, a database, an environment or a project deletes
nothing (and is not written to the audit log) and answers:

```
DELETE /api/apps/shop--staging--web?dry_run=true
DELETE /api/addons/shop--staging--pg?dry_run=true
DELETE /api/projects/shop/environments/qa-42?dry_run=true
DELETE /api/projects/shop?dry_run=true
```

- `dependents`: what depends on it, each with a `kind`, an `id` and a
  sentence: apps whose env or config files reference it (`web.URL`),
  services that wait for it (`depends_on`), apps that deploy its builds
  (`source.from_app`), apps linked to a database, apps sharing one of its
  domains ([path routing](/guide/edge)), databases refreshed from it,
  dashboard panels, uptime checks of its domains and the status page
  components showing them, alert rules scoped to it, the project's
  release pipeline, and a [GitOps](/guide/gitops) file in mode apply that
  would create it again on the next apply;
- `contents`: the apps and databases an environment's delete removes (a
  project is deleted only when empty: they are listed, with `refused`);
- `addons`: the add-ons only this app uses, which its delete keeps;
- `trash` (days and until when), `destroyed` and `kept`: what goes for
  good and what stays (volumes unless `purge_data`, backups already in
  the repository, pinned backups);
- `cost`: about what it costs a month at the cluster's
  [prices](/guide/costs), freed by the delete;
- `refused`: the delete would be refused, and why (a linked database,
  the last environment, a project that is not empty);
- `approval` and `freeze` for an app in a protected or frozen environment;
- `confirm`: something depends on it.

Only the project the target lives in is looked at: references, links,
`depends_on` and path routing never cross projects. The preview needs
the role the delete needs, but no step-up re-authentication and no
second admin under the two-person rule.

The UI's delete dialogs show it, and ask to type the name when something
depends on it. `flotila env delete` prints it and asks (`-yes` skips
both; without a terminal it prints it and goes on, and against a server
without previews, whose `GET /api/system` lacks `delete_impact`, it only
asks); the MCP tool `delete_impact` returns it.

## What the trash keeps

A delete **stops** the app or database right away: its Nomad job goes,
and with it its Consul services, so the edge stops routing its domains
and TCP/UDP ports. Its backup, cron, release, run, restore and build jobs
go too (an app's scheduled deploys are dropped; the followers of a git
app's builds become image apps, as on any delete). A database's backup,
WAL stream and drill jobs go, and so do the records of work in progress
on it (a rotation, maintenance, a refresh, a table restore, an upgrade,
dumps).

What it is **made of** stays until the purge:

- the record (its spec), moved to `flotila/trash/<project>/<env>/<name>`;
- an app's env, config files, env and deploy history, link variables,
  deploy hooks, badges, pull credentials and git token; a database's
  password and the passwords of its links' users;
- volumes (the data), and the backups in the backup repository: the
  scheduled forget does not run while the backup job is gone, so no
  snapshot expires in the meantime;
- the images an app was built into (image retention keeps an app in the
  trash's repository as it is).

Because the record is no longer among the live apps and databases, every
list, loop and check behaves as if it were deleted: it uses no quota, it
costs nothing but its volumes, and its domains and ports are free for
other apps.

## Restoring

A restore puts the record back and saves it again, like a `PUT` of the
same spec: the job, backups, cron jobs, links and the edge come back,
with the env and files that stayed. Before that it is checked like a new
app:

- its domains must still be verified for the project (with
  [domain verification](/guide/domains) on), and no other app may have
  taken one of its routes or its `tcp_port`/`udp_port` meanwhile: **409**
  names the one that has it;
- a database it links must be live: one in the trash is restored first
  (**409** says so);
- the project's [quota](/guide/concepts#quotas-and-usage) must have room
  (**422**).

A new app or database cannot take the name of one in the trash (**409**:
its env, files and password still live under that ID): restore or purge
it first.

## Purging

The loop purges entries whose time ran out (every minute, under a lease:
one replica works on each entry); **Purge** in the UI or `DELETE
/api/projects/{p}/trash/{id}` does it now. A purge removes everything a
delete without the trash removes: env, files, history, link variables,
the links' database users, pins, deploy records, badges, hooks. The
volumes go only when the delete asked for `?purge_data=true` (the entry
remembers it) or the purge does. A failed purge is retried every five
minutes and shown as failed in the list.

Tearing an environment down, deleting a project and closing a preview
skip the trash, and purge what the trash holds of that environment or
project.

## Settings

`trash_days` on the project (0-90, default 7; 0 turns the trash off, so
deletes are final again), in **Project settings → Trash**, the project's
`PUT`, `flotila.yaml` and Terraform's `flotila_project`. Changing it needs
the project's admin, and it applies to the next deletes (an entry keeps
the expiry it got).

Who may do what:

- deleting: as before (a deployer for apps, an admin for databases);
- `?purge=true` on `DELETE /api/apps/{id}` or `/api/addons/{id}` skips the
  trash: the project's admin only;
- the list: deployers of the project; restore and purge: its admins.

Events: `trashed`, `trash_restored` and `trash_purged` in the
[event log](/guide/events).
