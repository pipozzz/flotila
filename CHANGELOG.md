# Changelog

All notable changes to flotila, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[semantic versioning](https://semver.org/) with the 0.x rules described in
[Stability](https://flotila.dev/reference/stability).

Each release lists **Breaking / action needed** first: what changes
behaviour for existing setups and what to do when upgrading beyond the
usual steps in [Upgrading](https://flotila.dev/guide/upgrading). The
[GitHub release notes](https://github.com/pipozzz/flotila/releases) have
the full text with links to the docs.

## [Unreleased]

### Breaking / action needed

- Nothing. Existing clusters do not get the official template registry by
  upgrading: the setup checklist offers it as a new step, which can be skipped.

### Added

- A new cluster has the
  [official template registry](https://flotila.dev/guide/templates#the-official-registry)
  from the start: over 200 templates more than the built-in ones, fetched from
  GitHub once a day with the signature checked. Removing it stops the requests,
  and an upgrade does not bring it back (#1055).

### Changed

- A failed refresh of a template registry is tried again after an hour instead
  of a whole `refresh_hours`.

## [0.121.0] - 2027-01-02

A shorter app form: on a phone the page for editing an app with four cron
jobs is about half as long.

### Breaking / action needed

- Nothing.

### Changed

- The app form: cron jobs fold like services. A saved one shows its schedule
  and command on one line; one with an error opens by itself when you save.
- The app form: the four sources and the backup choices sit two by two,
  add-ons you have not linked sit side by side on a wider screen, and the
  text above the environment variables is two sentences. *Insert reference*
  lists what a value can take from other apps, databases and secret stores.

## [0.120.0] - 2027-01-02

flotila on a phone: logs you can read, and no button or column cut off.
CrowdSec gets addresses it never blocks.

### Breaking / action needed

- Nothing to do. CrowdSec's Local API and agents restart once after the
  upgrade. The log views forget a saved *Wrap* and *Relative times* once.

### Added

- **Never blocked** on Edge → CrowdSec: addresses and ranges CrowdSec leaves
  alone, with *Add my address*; saving lifts their bans (#1022).

### Changed

- CrowdSec no longer bans an address for a few 403 or 404 answers on admin
  pages (`http-admin-interface-probing`): setting up an app's own admin page
  did that.
- Logs on a phone: the message has the full width under its time and level
  and wraps until you turn *Wrap* off; the filters of the log search sit two
  in a row, and a line's source and buttons no longer take a line of their
  own.
- On a phone, the unread count sits on the bell and *Mark all read* next to
  the title of the Inbox.

### Fixed

- On a phone, *Promote* and *Resync* of a database replica, *Delete* of a
  build image, *Revoke* of an API token and *Remove* of a sign-in provider
  were cut off with no way to reach them. Sixteen tables (replicas,
  instances, volume sizes, insights, traffic and others) now scroll
  sideways inside their card.
- Table columns no longer shrink to a few letters a line, and the users list
  and the *Columns* menu fit a tablet.

## [0.119.0] - 2027-01-01

An app's own database inside a shared add-on gets the same tools as the main
one.

### Breaking / action needed

Nothing.

### Added

- Query insights and index advice, restoring single tables and imports of an
  external database work with any database inside a Postgres, MySQL or MariaDB
  add-on: choose it in the **Database** list, or `-database NAME` with
  `flotila addon restore -table` and `flotila addon import`.

### Fixed

- The environment schedules card was squeezed on a phone.

## [0.118.0] - 2027-01-01

A Redis or Valkey that fills up no longer crashes.

### Breaking / action needed

- Redis and Valkey without a `maxmemory` of their own get one: 60 % of their
  memory, 50 % with a policy that evicts keys. New ones have it at once, existing ones from the next time their
  settings are saved (which restarts them). One that already holds more then
  refuses writes: give it more memory or set a higher data limit.

### Changed

- A full Redis or Valkey answers writes with an error, or evicts keys when its
  policy says so, instead of being killed for its memory. The form shows the
  automatic limit, the add-on's page the one in force, and `flotila addon scale
  DB -max-memory auto` returns to it.

## [0.117.0] - 2027-01-01

Saving an app's form no longer breaks a command that holds quotes, and deleting
an app can take the add-ons that only it uses with it.

### Breaking / action needed

- Nothing.

### Added

- `flotila addon scale DB` shows and changes an add-on's CPU and memory
  (`-size`, `-memory`, `-cpu`) and the data limit of Redis and Valkey
  (`-max-memory 400mb -policy allkeys-lru`). `flotila nodes` shows the cloud
  server of each node that flotila or an autoscaling group made.
- Deleting an app offers to delete the add-ons that only it uses: a checkbox
  in the dialog, `flotila apps delete APP -addons`, `addons` in the impact
  preview. They go to the trash with the app and **Undo** brings all back.
  Until now they stayed running without a word.
- A live demo of the UI on sample data at
  [flotila.dev/demo](https://flotila.dev/demo/), linked from the home page,
  the README and the Features page. It runs in the browser only and sends
  nothing anywhere (#1054).

### Changed

- The [HTTP cache](https://flotila.dev/guide/edge#http-cache) keeps responses up
  to 1 MiB (128 KiB before, which left out many HTML pages), and its memory is
  bounded by their real size, so it also holds more small ones. Needs the edge
  image `2.11-8`: update the edge on the Components page.
- The size of a Redis or Valkey is where one looks for it: the data limit
  (`maxmemory`) and what happens when it is reached stand right under the memory
  in the form, not in a folded group, and the add-on's page shows both under
  *Size* with a link to change them. The form also says that a volume has no size
  to set.
- The Uptime Kuma template installs version 2 (`2.0.0`), with ping monitors that
  work and 512 MB of memory. An app made from the template before is offered the
  update and keeps its monitors, sign-in and history: the first start of version 2
  converts them, which can take long with a lot of history. Back up its volume
  first; there is no way back to version 1 without that backup.

### Fixed

- A server that an autoscaling group made can be removed by hand: drain the
  node, then **Remove and delete its server…** in its menu on the Cluster page
  or `flotila nodes remove NODE`. Until now only the group itself could delete
  it, so the servers of a group that was turned off stayed and kept costing
  money.
- Opening and saving an app's form broke a command that holds quotes, such as
  the multi-line start scripts of templates (Sure, among others): it was cut
  apart at the quotes and the app stopped starting. Commands now survive the
  form as they are, and one with several lines is edited over several lines.
  An app broken this way: roll it back on its Deploys tab.
- *Review changes* no longer scrolls sideways with a long value.

## [0.116.0] - 2027-01-01

A temporary user for a database that an app has for itself inside an add-on.

### Breaking / action needed

- Nothing.

### Added

- Temporary credentials for a database that an app has for itself inside an
  add-on: **Database** in the form and in Connect, `database` in the API,
  `flotila addon connect -database`. `flotila dev` makes one for such a link
  instead of skipping it.

## [0.115.0] - 2027-01-01

The databases that apps have for themselves inside one add-on are now in the
Console and Schema tabs and in restore drills.

### Breaking / action needed

- Nothing.

### Added

- The Console and Schema tabs of a Postgres, MySQL or MariaDB add-on show the
  databases its apps have for themselves: pick one from the list. `flotila addon
  query` and `schema` take `-database NAME`, the API and MCP tools `database`.

### Fixed

- A restore drill without a check of its own counts the tables of every database
  in the add-on (`main: 0, blog: 42`). Until now it looked only at the main one,
  which is empty when each app has a database of its own.
- The list of deploys marks a failed deploy as failed, and as current the one
  that runs instead of it, on the Deploys tab, in `flotila deploys` and in the API
  (`failed`).

## [0.114.0] - 2027-01-01

Shared storage's database servers are updated with one button, one server at a
time.

### Breaking / action needed

- Nothing.

### Added

- **Update servers** on the Shared storage page (`flotila storage update`)
  installs the updates of the database servers' packages and restarts a machine
  that needs it: a standby first, the primary last, after the updated server took
  over. The page shows how many updates wait on each server, and how many of them
  are for security. flotila starts no update by itself
  ([docs](https://flotila.dev/guide/shared-storage#update-the-servers)).
- `flotila nodes drain NODE` and `flotila nodes resume NODE`.

### Changed

- **Add node** and shared storage's servers suggest the size with more memory
  when two cost the same.

## [0.113.0] - 2027-01-01

**Add node** can make the machine: flotila creates the server in your cloud
account and it joins the cluster by itself.

### Breaking / action needed

- None.

### Added

- **Cluster → Add node → More capacity → Create it for me**: choose the
  location and size at Hetzner or DigitalOcean and see the price. Removing the
  node later deletes the server, too. *My own machine* still prints the
  command. Also `flotila nodes add` and `flotila nodes remove`.

### Changed

- The Cluster page's node list fits a laptop's screen: its buttons are no longer
  cut off.
- Removing a node asks for your password again when you signed in long ago.
- A cloud account cannot be removed while a node runs on a server flotila made
  in it.

### Fixed

- The reserved CPU and memory of a node, the capacity check and autoscaling
  counted init tasks that had ended: a node could show more than 100%.

## [0.112.1] - 2027-01-01

Changing the primary of shared storage no longer fails a write, and deleted
projects, apps and add-ons leave less behind.

### Breaking / action needed

- None. Upgrade the cluster as usual before you use **Make primary**: the fix
  is in the part that runs on the nodes.

### Fixed

- **Make primary** on shared storage could end a write in an I/O error: for a
  moment a node still talked to the old primary, already read-only. It now waits
  for the new one.
- Changes waiting for approval, and access asked for or granted, go away with
  their project or environment. They stayed, and a later project of the same
  name found them.
- Deleting an add-on removes the job and the copy of its password that a
  restore left behind, and deleting an app that was never built removes the
  environment of its cron entries.
- A status page's long address no longer widens the page on a phone.

## [0.112.0] - 2027-01-01

Shared storage can hand over its primary database server on request and has
a command of its own.

### Breaking / action needed

- None: the usual upgrade of the control plane. The database servers need
  nothing.

### Added

- Shared storage: **Make primary** hands the metadata database over to the
  standby in a few seconds without losing anything, e.g. before the primary's
  machine is restarted (`POST /api/shared-storage/servers/{name}/primary`).
- `flotila storage`: the state, servers and volumes of shared storage, and
  `primary`, `add`, `remove`, `backup` and `copy`.

## [0.111.0] - 2027-01-01

A deploy that failed says so everywhere, and pages no longer scroll
sideways on a phone.

### Breaking / action needed

- `flotila deploy -wait` now fails (exit status 1) when the new version
  failed and Nomad went back to the one before. It said the old version "is
  live" and exited 0, so a CI job could pass on a failed deploy. Upgrade the
  control plane and the CLI.

### Added

- `flotila approvals show ID`: what a waiting change would change, old and
  new.
- A plan says which of its environments are frozen.

### Changed

- The app page shows one banner for a deploy that waits for an approval or a
  canary's promotion, not two. The canary's says its share of the traffic
  and when it promotes itself.
- A change of nothing but the image reads "deploy IMAGE to APP" among the
  approvals, and asking for the same change twice keeps one request.

### Fixed

- After a failed deploy the app page, Diagnose, the events and the commit
  status on GitHub and GitLab showed Nomad's return to the old version as a
  successful deploy.
- The reason of a failed deploy named the image that runs now, not the one
  that failed.
- Aborting a canary that was deployed over another waiting one put back the
  settings of that one, not of the version that runs.
- `flotila apply` could not go through a deploy freeze with an admin's
  override, and scaling by hand was refused during a freeze although it is
  not a deploy.
- On a phone the pages for a new image watch, a new autoscaling group and
  imports, and a few cards with long names, were wider than the screen.

## [0.110.0] - 2027-01-01

Previews need no DNS of their own and start faster; the backup repository
is set from the command line too.

### Breaking / action needed

- None.

### Added

- **Previews without a domain of their own**: on a cluster with an apps
  domain, pull request and branch previews get names under it. Turning them
  on needs no DNS record.
- `flotila backups`: show, set and test the backup repository and the second
  one from the command line.

### Changed

- The first build of a preview reuses the build cache of the app it was
  copied from.
- The service map shows a paused app and one waiting for its first build as
  that, not as stopped.

### Fixed

- Opening a preview could take longer than GitHub and GitLab wait, so they
  showed the webhook as failed (GitLab then stops sending). It is answered
  within 7 seconds and the work goes on.
- The fields of the preview settings no longer overlap.

## [0.109.0] - 2027-01-01

A copied environment has working addresses, and comparing environments
shows only real differences.

### Breaking / action needed

- Copying an environment on a cluster with an apps domain gives its web
  services public addresses: those whose source has a domain. Before, the
  copies had none.

### Added

- **Addresses for a copied environment**: each web service that has a domain
  gets its own name under the apps domain, with the settings that need one
  (sign-in, basic auth, rate limits). The result lists the links.
- *Copy environment…* and *Compare and promote* in the environment's ⋯ menu.

### Changed

- Comparing environments leaves out what each has its own of: automatic
  addresses, ports at the edge and add-ons' internal ports.

### Fixed

- On clusters of several servers, an app or add-on saved a moment ago could
  be reported as missing, and a change right after another could start from
  the older settings.

## [0.108.0] - 2027-01-01

Restoring from the trash works on clusters of several servers, and a
restore from a backup keeps the data it replaces.

### Breaking / action needed

- Restoring a whole backup into an add-on now backs up its current data
  first, so it takes longer. `"skip_backup": true` (`-skip-backup`) leaves
  it out.

### Added

- **A backup before a restore**: what the add-on held is listed as a
  *pre-restore* snapshot; restoring that undoes the restore.
- *Undo* in the message after an app or add-on moved to the trash.
- `flotila plan` says when a new add-on has no backups.

### Changed

- *Turn on backups* opens the form with backups turned on, and the restore
  dialog offers masking only when there are masking rules.
- Asking for a backup while backups are off says how to turn them on.

### Fixed

- **Restoring an app or add-on from the trash** failed with "is in the
  trash" on clusters with more than one server.
- An add-on link without `addon` in `flotila.yaml` says which field is
  missing.
- The address `#/apps/<id>/settings` opens the Settings tab.

## [0.107.0] - 2027-01-01

One command on your computer turns bare servers into a cluster.

### Breaking / action needed

- Nothing.

### Added

- **`flotila cluster create HOST...`** builds a cluster over SSH from your
  computer: installs the first server, joins the others and prints the
  sign-in link.

## [0.106.0] - 2027-01-01

Status pages, webhooks and environment schedules live in `flotila.yaml` too,
and a deleted project leaves nothing behind.

### Breaking / action needed

- Nothing. Projects deleted before this release may have left uptime checks
  and alert rules: `flotila checks` and `flotila alerts rules` list them.

### Added

- **Status pages, webhooks and environment schedules in `flotila.yaml`**:
  `status_pages`, `webhooks` and an environment's `schedule`, exported,
  planned, applied and pruned like uptime checks.
- **`flotila rollouts` and `flotila watches`**: how far a rollout is, pause,
  resume or abort it; look for new image tags now.

### Fixed

- **Deleting a project left things behind**: its uptime checks kept running,
  and its status pages, alert rules, alert endpoints, on-call policies and
  schedules, image watches, CI trust rules and secret stores stayed, also for
  a later project of the same name. They go with the project now.

## [0.105.0] - 2027-01-01

What watches a project now lives in `flotila.yaml`, and the CLI manages
uptime checks, alerts, users and teams.

### Breaking / action needed

- Nothing.

### Added

- **`flotila checks`**: uptime checks with their state; `run`, `pause`,
  `resume` and `delete`.
- **`flotila alerts rules`, `silence` and `unsilence`** (admins): the rules in
  force, and quiet for a rule or one firing alert (`-for 2h`).
- **`flotila users` and `flotila teams`** (admins): roles, disabling and
  deleting accounts, team members and the project roles a team gives.
- **Uptime checks and alert rules in `flotila.yaml`**: `checks` and a
  project's own `alerts`, exported, planned, applied and pruned like
  dashboards, and shown by *Show as code*.

### Fixed

- *Show as code* of an env group for the whole project gave a file without
  environments, which the plan refused.

## [0.104.0] - 2027-01-01

A new cluster without reading the manual: bootstrap.sh asks for what it
needs, works without a domain and ends with a link that makes your account.

### Breaking / action needed

- A **new** cluster set up without `--domain` is no longer hidden: it gets a
  temporary public name made from its address. Pass `--domain off` to keep
  the admin UI off the internet. Existing clusters do not change.

### Added

- **bootstrap.sh asks** for the domain, the apps domain, an e-mail address
  and a backup bucket when it runs on a new server without flags. Enter
  skips a question; with any flag it asks nothing, as before.
- **Without a domain** a new cluster answers at
  `flotila.<address>.sslip.io` over HTTPS, with an apps domain beside it.
  `--domain` replaces it later.
- **A sign-in link** at the end of bootstrap.sh makes the first admin
  account: it works once, for 24 hours, and only while nobody has an account.

## [0.103.0] - 2026-12-31

The UI on a phone, every project setting in `flotila.yaml`, and flotila from
Pulumi.

### Breaking / action needed

- Nothing beyond the usual steps.

### Added

- **`flotila.yaml` holds every project setting**: `signatures`, `access`,
  `digest`, `pipeline` and `costs` are exported, planned and applied too. A
  setting the file leaves out stays as it is; `{}` removes it.
- **Pulumi**: the Terraform provider works through `pulumi package add`; the
  docs show how, with a program to start from.
- Terraform provider: a project's `digest`.
- `flotila ui`: `a` lists the firing alerts.

### Changed

- **On a phone** the text of cards, lists and tables keeps a readable width
  instead of a column of three words beside the buttons.

### Fixed

- `flotila ui`, `flotila top` and the *Live usage* card call an app *down* or
  *degraded* when its instances run but fail their health check (`unhealthy`
  in `GET /api/usage`), like the app's page.
- Terraform: `domains = ["auto"]` no longer shows a change on every plan.
- `budget: {}` and `terminal: {}` in `flotila.yaml` remove the setting; the
  plan said so, but the apply kept it.
- Error titles and their alerts have no terminal colour codes.
- The docs said the Terraform provider is in the Terraform Registry. It is not
  yet: they show how to build it.
- After applying a file the Plan page leads on to the project.
- The deploy panel no longer calls an ordinary deploy a "canary, % of traffic".

## [0.102.0] - 2026-12-31

What a new user stumbles over on the first day: a wrong port is named in under
a minute, a new app fills itself in from its image, and a project file asks for
its values.

### Breaking / action needed

- Nothing beyond the usual steps.

### Added

- **A failing health check is explained while the deploy still runs**: 45
  seconds after an instance starts without passing it, not after the 10-15
  minutes of the deadline. When the image listens on exactly one other port, a
  button next to the explanation sets it.
- **A project file asks for its `${NAME}` values** in the UI (Plan and *Deploy a
  repository*); domains are filled in from the cluster's apps domain. `POST
  /api/plan` and `/api/apply` take `{"file", "vars"}`.
- The Backups tab says that a backup is running, and shows its snapshot and size
  when it ends.
- An app's Settings tab lists its services with their port, size and domains.
- The app form points to a new add-on when the image is a database's
  (`postgres`, `redis`, …).
- `GET /api/apps` has `unhealthy` per service.

### Changed

- An app is *Running* only when its instances pass their health check, and
  *Down*, not *Stopped*, when a failed deploy left nothing running.
- Why a deploy ended is said in flotila's words instead of Nomad's.

### Fixed

- The app form fills in the port, volumes, name and domain from the image again.
- *Leave this page?* no longer comes up after the form was saved.
- A new database shows no error while it starts for the first time.
- A template's own database is no longer reported as "already in production"
  while the template deploys.
- *Roll back* is not offered on an app that has nothing to go back to.
- A chart with a single value shows it.

## [0.101.0] - 2026-12-31

Shared storage replaces a lost database server by itself, and its bucket's keys
can change while apps run.

### Breaking / action needed

- Nothing beyond the usual steps. Replacing lost servers is off until you turn
  it on: a new machine costs money.

### Added

- **Replace a lost database server by itself** (Shared storage → Settings): when
  a server flotila made in a cloud account does not answer for 15 minutes, it
  makes a new one of the same size and removes the lost one from the pair
  ([docs](https://flotila.dev/guide/shared-storage#replace-a-lost-server-by-itself)).
- **New keys for the bucket of shared storage** while there are volumes: running
  apps go on with them within a minute, without a restart
  ([docs](https://flotila.dev/guide/shared-storage#change-the-bucket-s-keys)).

## [0.100.0] - 2026-12-31

The metadata of shared storage is restored from its backup with one button.

### Breaking / action needed

- Notification channels that have every alert ticked now also get the alerts
  later versions add, starting with *Shared storage down*, *Shared storage
  degraded* and *Volume move failed*. Untick an alert to keep it off.

### Added

- **Restore the metadata** of shared storage, to the latest state or to an
  earlier moment: the servers restore the backup, missing files come back from
  the second bucket and the apps start again by themselves
  ([docs](https://flotila.dev/guide/shared-storage#restore-the-metadata)).
- When both database servers were lost and made new, flotila says so and does
  not use their empty database, so no app starts with empty volumes.

### Fixed

- The agent of a shared storage database server stopped once the server had
  been up for some months, so its settings, backups and reports stopped, too.
- *New error* alerts for lines that are none: a coloured `INFO` line with the
  word "error" in an address counted as an error.

## [0.99.0] - 2026-12-31

flotila tells you when something is wrong with shared storage.

### Breaking / action needed

- Nothing beyond the usual steps. A notification channel set to chosen events
  needs *Shared storage down* and *Shared storage degraded* ticked.

### Added

- **Monitoring of shared storage**: alerts within minutes when the metadata
  database or the S3 bucket does not answer (`storage_down`), and when the
  standby, a server, a node, the disk space or a backup needs attention
  (`storage_degraded`). Before, only an hourly check looked, and it stayed
  silent about a lost standby
  ([docs](https://flotila.dev/guide/shared-storage#monitoring)).
- Charts on the Shared storage page: response time of the database and the
  bucket, how far the standby is behind, size of the volumes, CPU, memory and
  disk of the database servers.

## [0.98.0] - 2026-12-31

A service with volumes on shared storage can run as several instances.

### Breaking / action needed

- Nothing beyond the usual steps. Once a service uses *Allow several instances*,
  do not go back to an older release: it does not know who holds its volumes.

### Added

- **Several instances on one volume** (`concurrent_volumes`): a service with
  volumes on shared storage can have more instances, autoscaling, canary deploys
  and deploys without a break. Press **+** next to its instances. Not for apps
  with an SQLite database in the volume
  ([docs](https://flotila.dev/guide/shared-storage#several-instances)).
- The docs say how fast shared storage is, measured next to a node's disk.

### Fixed

- *Back up now*, *Copy now* and *Restore files* of shared storage showed an error
  although they had started.
- The Shared storage page no longer runs off a phone's screen with a long bucket
  address.

## [0.97.0] - 2026-12-31

Shared storage needs less from you: its backup, both servers and moving apps
are a button each.

### Breaking / action needed

- Nothing beyond the usual steps. When the Shared storage page says that the
  metadata is not backed up, choose *Back up there*.

### Added

- **Shared storage backs up to the cluster's backup repository** without entering
  a bucket or keys, and follows when they change
  ([docs](https://flotila.dev/guide/shared-storage#backups)).
- *Add server* creates both database servers at once; at Hetzner they run on
  different physical machines.
- The Shared storage page moves volumes from a node's disk: *Move here…* at each
  service.

### Changed

- The move dialog and the app form say that apps with an SQLite database are
  better left on a node's disk.

## [0.96.0] - 2026-12-31

flotila creates the database servers of shared storage by itself.

### Breaking / action needed

- Nothing beyond the usual steps. An autoscaling group can no longer be named
  `flotila-storage`.

### Added

- **Shared storage: *Add server* creates the machine for you.** Choose a location
  and a size; flotila creates the server at Hetzner or DigitalOcean in the
  cluster's private network and it installs itself at its first boot. The
  command for a machine of your own stays as the other choice
  ([docs](https://flotila.dev/guide/shared-storage#servers-flotila-creates)).
- The Shared storage page lists apps whose volumes are still on a node's disk.

### Fixed

- Shared storage could take more than a quarter of an hour to mount after it was
  set up: its plugin gave up before the nodes had installed what it needs.
- A volume made while shared storage was still being set up went to a node's disk
  without a word; the deploy now says so.

## [0.95.0] - 2026-12-31

Even out the nodes with one button, and moved services keep their data.

### Breaking / action needed

- **Upgrade flotila on every server node** (*Cluster → Upgrades → flotila*
  does): until then central logs, metrics and other data on a node's local disk
  are lost when their service leaves the node, for example with a drain. The
  upgrade signs Nomad's server certificate again and restarts Nomad on each
  server; apps keep running and join commands stay valid.

### Added

- **Rebalance.** *Cluster → Node pools → Rebalance…* shows which running
  instances would move to emptier nodes and moves them one after the other
  ([docs](https://flotila.dev/guide/cluster#rebalance)).

### Fixed

- Services that keep data on a node's local disk (central logs, metrics,
  tracing, profiling, CrowdSec, a build registry without S3) started empty when
  they moved to another node: Nomad refused the copy because the server nodes'
  certificate lacked the name `client.global.nomad`. A health check names nodes
  that still have the old certificate.
- The command for a database server of shared storage stopped on a new machine
  with `install: invalid user: 'postgres'`.

## [0.94.0] - 2026-12-31

New instances can go to the emptier servers instead of filling one after the other.

### Breaking / action needed

- Nothing beyond the usual steps.

### Added

- **Fill or spread.** *Cluster → Node pools → New instances* chooses whether
  Nomad fills one node before the next (as until now) or prefers the emptier
  ones, which suits a fixed set of servers. Running instances stay until their
  next deploy.

### Changed

- **Template registries are at the top.** The Templates page shows them in one
  line above the gallery, which opens to refresh, edit or add one.

## [0.93.0] - 2026-12-31

App volumes that are not tied to a node: shared storage on S3, as a preview.

### Breaking / action needed

- Nothing for clusters upgraded with **Cluster → Upgrades → flotila** or with
  `bootstrap.sh` on every node: both apply the control plane's new ACL rules and
  the node agent that shared storage needs. If you apply the policies yourself,
  apply `deploy/acl/flotila-cp.hcl` again.
- Shared storage is off until you set it up. It has not run on production
  clusters yet, and restoring its metadata is a manual step: try it with an app
  you can restore from a backup.

### Added

- Volumes can be read-only for a service (`read_only`), and on shared storage
  limited in size (`size_gb`).
- **Shared storage (preview)**: app volumes that are not
  tied to a node, on JuiceFS with an S3 bucket and a Postgres pair outside
  Nomad. flotila installs the database servers (one command per machine,
  `storage-server.sh`) with Patroni, a firewall, certificates and backups to
  a second bucket, and the daemon on each node; the new Shared storage page
  sets it up and shows its state. It moves a volume when Nomad
  reports its node down. New services get their volumes there
  (`storage: shared` or `node`), backups and restores included; **Move
  volumes** on the app's page and `flotila apps move-volumes` copy existing
  ones there or back. The files are copied to the second bucket every hour and
  **Restore files** brings missing ones back
  ([#995](https://github.com/pipozzz/flotila/issues/995),
  [docs](https://flotila.dev/guide/shared-storage)).

### Fixed

- A one-off run's variables, which hold the app's env, are removed before its
  job, so they do not stay behind when the removal fails halfway.

## [0.92.0] - 2026-12-31

Several apps can share one database add-on, each with a database and a user of its own.

### Breaking / action needed

- Nothing beyond the usual steps.

### Added

- **A database per app inside one add-on.** Link several apps to the same
  Postgres, MySQL or MariaDB add-on and give each link a `database`: flotila
  makes it with a user of the app's own, closed to the other apps. Backups,
  restores, clones and major upgrades carry them all. In the app form, in
  `flotila.yaml`, in Terraform and as `flotila addon dump -database`
  ([docs](https://flotila.dev/guide/database-users#a-database-per-app), #1024).

### Changed

- **Backups of Postgres add-ons take every database on the server**, also those
  you made by hand, not only the main one. Snapshots grow by their size.
- The short form of a new app no longer asks for secret and not secret keys;
  they are under *Show all settings*. A new add-on shows the CPU it reserves
  instead of 0.
- The Directus template says what Directus 12 does without a license key: no SSO,
  no custom permission rules, and a limit for sites upgraded from older versions.
- The screenshots on flotila.dev show today's tabs.

### Fixed

- **Apps keep their database rights after a restore.** Users per app (a link's
  `role`) lost access to restored tables until an app was saved again.
- **Copies of an environment and previews keep a link's `role` and
  `env_parts`.** They fell back to the shared user and the default variables.

## [0.91.0] - 2026-12-31

The Cluster page shows what runs in each node pool, and an outage no longer makes an autoscaling group add a server.

### Breaking / action needed

- Nothing beyond the usual steps.

### Added

- **Node pools at a glance.** The Capacity card on the Cluster page is now *Node
  pools*: next to what is reserved and free it lists each pool's nodes, a link to
  its autoscaling group, and the apps and add-ons that use the pool. It warns
  when some may run only in a pool without a ready node.
- **Memory a template needs.** Each card in the template gallery says how much
  memory the template reserves with its default settings, add-ons included.

### Changed

- **The Ghost template deploys Ghost 6.** It also turns off the code Ghost mails
  when staff sign in on a new device, which locked admins out on a site without
  mail. Ghost sites you already run stay as they are; template updates offer
  them the change, back up first.

### Fixed

- An autoscaling group added a server when a node came back after an outage:
  the edge waited a moment for its port there, which counted as an instance
  without room. Jobs that run once on every node do not count now.

## [0.90.2] - 2026-12-31

Edge DNS fails over as fast for names you had before, and CrowdSec leaves people signed in with a token alone.

### Breaking / action needed

- Nothing beyond the usual steps.

### Fixed

- With CrowdSec on, opening **Templates** while signed in with the install or
  an API token still got the address blocked: the logos are asked for without
  the token. Only refused sign-in attempts count now.
- **Edge DNS kept the old TTL of records you had made by hand** (often 5
  minutes or more), so visitors were sent to a dead node that much longer. At
  Cloudflare such records now get edge DNS's TTL and become DNS only.
- CrowdSec's agents no longer restart each time flotila's replicas change.

## [0.90.1] - 2026-12-31

CrowdSec no longer blocks an admin for using flotila's own UI.

### Breaking / action needed

- Nothing beyond the usual steps. Clusters with CrowdSec on should not wait:
  with v0.90.0, opening **Templates** could get your address blocked. If you
  are locked out, it ends by itself after 4 hours, or open the UI from another
  address and unblock yours under **Edge → CrowdSec**.

### Fixed

- **CrowdSec blocked admins who browsed the UI.** A page asks the API for many
  paths, the template gallery's logos over a hundred, which read as an
  aggressive crawl. The UI's own requests do not count any more; refused
  sign-ins still do.
- Turning on *Let edge DNS keep \*.…* for an apps domain that also covers
  flotila's own (`admin.` under it, as bootstrap.sh sets it up) was refused.

## [0.90.0] - 2026-12-31

Autoscaling groups count only the servers they make, so a group beside your own nodes reacts to load.

### Breaking / action needed

- **The range of a cluster autoscaling group (`min`, `max`, `desired`) counts
  only the servers the group made**, not the nodes you added to the pool
  yourself. The upgrade lowers the range of existing groups by those other
  nodes, so no pool gets bigger on its own: 3–6 beside three nodes of your
  own becomes 0–3. Check the range under **Autoscaling**, and change `min`
  and `max` in Terraform before the next `terraform apply`, which would
  otherwise set the old numbers with their new meaning.
- The data schema moves to v6: until the upgrade is done, replicas of the
  older version are read-only.

### Added

- **Logos and stars in the template gallery.** Templates from the official
  registry show their project's logo and GitHub stars, sort by them or A–Z,
  link the repository and website, and a project its authors archived is
  marked. They arrive with the registry's next refresh; other registries can
  add them with [two optional files](https://flotila.dev/guide/templates#logos-and-stars).

### Changed

- An autoscaling group's page lists the servers it made; the pool's other
  nodes are folded below, and the load says how many nodes it is spread
  over.

### Fixed

- A group whose pool had more nodes of your own than its desired count never
  added a server, however full the pool was. It now does.

## [0.89.0] - 2026-12-31

Shorter admin pages, and metrics of the control plane that arrive.

### Breaking / action needed

- Nothing beyond the usual steps. If you scale a service by the length of a
  queue, it starts to work with this release (see Fixed).

### Changed

- **Users has two tabs**: People (users, invites, teams, single sign-on) and
  Security (two-factor, password, session and token policies, hardening,
  two-person rule, rate limits, lockdown).
- **Cluster** starts with the nodes; a node's actions are in its ⋯ menu
  instead of running off the table, and flotila's internal labels are not
  shown.
- **System** starts with updates and both backup repositories; the history of
  data migrations is folded at the end.
- **Notifications** shows your alert rules and folds the built-in ones; a
  channel lists five of its events with the rest behind a click.
- **CrowdSec** has one row per blocked address. Findings and terminal
  sessions on the Security page come a few at a time.
- The website has a [changelog page](https://flotila.dev/changelog), and
  *What's new* on its Features page follows the releases by itself.

### Fixed

- **The cluster's Prometheus could not read the control plane's metrics**:
  the file with its token was readable to root only and Prometheus does not
  run as root. Autoscaling on the length of a queue never got a value
  because of it.
- **CPU and memory reserved on a node left out flotila's own services** (logs,
  metrics, CrowdSec) on the Cluster page and when picking
  the node with the most room for a new volume.
- **The scanning settings on the Security page showed the defaults**, with
  *Scan images* off, instead of what was saved. Pressing Save there turned
  image scanning off: check it if you saved that form.
- **Unblocking an address in CrowdSec** lifted only one of its blocks when
  several scenarios had caught it, so it stayed blocked.
- The Components page named the build registry's helper image instead of the
  registry's own.
- **Databases with automatic failover come back after Nomad lost its
  quorum.** When the servers had no leader for longer than 40 s, every
  member stopped (so that no two primaries run) and stayed stopped once the
  quorum was back, until someone redeployed the database. The control plane
  now starts them again within seconds. Databases without `failover` and
  apps were not affected. See [Automatic
  failover](https://flotila.dev/guide/database-replicas#automatic-failover).
- **An app shows as Updating while a deploy adds instances**, not
  Degraded; Degraded and Down are for instances that crashed or failed
  to start.

## [0.88.0] - 2026-12-30

Shorter database and app pages.

### Breaking / action needed

- Nothing beyond the usual steps.

### Changed

- **A shorter database page**: the overview keeps the health, instances,
  connection, linked apps and notes. Charts and volume sizes are under
  Insights → Metrics; users, extensions, parameters, version updates and
  deleting are on a new **Settings** tab. The edit form shows the engine
  instead of a list of those you cannot pick.
- **Query insights show your apps' queries only**, not flotila's own; the
  schema browser leaves out what an extension brought.
- **The app page** lists only the instances that run or failed, not the ones
  a deploy replaced; the JSON definition on Settings is folded; a long list
  of vulnerabilities shows 20 at a time.

### Fixed

- The largest tables of a new PostgreSQL database said *~0 rows* until its
  first ANALYZE.
- An almost empty Redis no longer warns about fragmentation.
- App cards on a project's map were too narrow to read with one app or a
  medium-wide window.
- Editing an app opened its Runtime settings as if container options were
  set, although only the default was.

## [0.87.0] - 2026-12-30

Databases keep their address.

### Breaking / action needed

- Nothing to do when upgrading. The first saved change that restarts an
  existing PostgreSQL, MySQL, MariaDB, Redis or Valkey database gives it its
  lasting address and redeploys its apps once.

### Changed

- **Databases without replicas keep one address too** (PostgreSQL, MySQL,
  MariaDB, and now Redis and Valkey): a change of memory or parameters, a
  version update or a move to another server no longer restarts the apps,
  they reconnect. An existing database gets its address with the next saved
  change that restarts it anyway; its apps are then redeployed once.

### Fixed

- **Edge DNS** in the UI takes wildcard names like `*.apps.example.com`, as
  the API does, and offers the apps domain's one.
- **The health checks say when Edge DNS is missing**: without it a machine
  that dies stays in DNS and some visitors are still sent to it.

## [0.86.0] - 2026-12-30

Search for templates.

### Breaking / action needed

- Nothing to do.

### Added

- **Search for templates** by name, purpose, image or database, on the
  Templates page and when you start an app from a template. That list also
  shows all its templates at once; with a large registry the last ones took
  seconds to appear.

### Fixed

- **`flotila deploy -wait` goes on through a short outage**: a machine that
  dies during a build made it end with `HTTP 502` though the build went on
  and was deployed. It now keeps asking for up to three minutes.

## [0.85.0] - 2026-12-30

Country rules in one click, and builds that wait for the registry.

### Breaking / action needed

- Nothing to do. If an earlier upgrade removed your country database, turn it
  on again on the Edge page.

### Added

- **The country database with one click**: *Turn on* on the Edge page takes
  DB-IP's free one, and flotila moves to each new month's file by itself
  (the edge restarts at night, one node at a time). Another file by URL and
  checksum still works.

### Fixed

- **A build no longer fails when the registry is away for a moment**: when
  its machine dies, the registry starts on another one in about two minutes;
  the build now waits up to five and pushes again.
- **The log of a new build** is shown from its start. It said *task "build"
  not started yet* and stayed so while the node downloaded the builder.
- The list of builds no longer cuts off commits and buttons.
- **Country rules stop working some time after they were set up**: DB-IP
  removes files after two months, and an edge node that started after that
  could not download its database. DB-IP databases set by hand are now kept
  current too.
- **An upgrade no longer resets settings made in the UI**: the country
  database (without it an *allow* list refused everyone), and what the
  Components page saved for the edge, logs, tracing, profiling and the
  autoscaler.

## [0.84.0] - 2026-12-30

One bucket for backups and build images, and flotila says why an app is
down.

### Breaking / action needed

- **API**: the `status` of an app or add-on in the lists is now `failed`, not
  `pending`, when its instances failed or were lost and none runs or starts.
  Scripts that read `pending` there need to know `failed` too.

### Added

- **One bucket for backups and build images**: the build registry can use the
  backup repository's S3 bucket and keys instead of asking for its own;
  turning on *Survive a machine failure* picks it. New keys for the backups
  reach the registry too.

### Changed

- **An app that lost its instances shows as Down**, not Deploying, and its
  page says why also after a good deploy: the node its volume lives on is
  down, a crash, a failing health check, and when the next instance starts.
- **−/+ for the instances of a service** only picks the number; a *Scale
  to N* button applies it. One stray click used to deploy.
- **Maintenance** on the app page asks before visitors get the maintenance
  page; ending it is still one click.
- **Deleting a project** is in the environment's "⋯" menu, and the Danger
  zone lists what is still in the project instead of asking to tear down
  the last environment, which cannot be done.

### Fixed

- **The "⋯" menu of an environment** is no longer drawn under the map,
  and hovering the edge there no longer draws domains behind the cards.
- **CrowdSec no longer bans the cluster's own nodes** when the build
  registry has a domain: Docker's first request without a password and its
  questions for missing layers looked like an attack, and nodes then got
  `403 Forbidden` when they pulled an image.

## [0.83.0] - 2026-12-30

Databases with replicas keep one address.

### Breaking / action needed

- Upgrade the nodes too (Cluster page → Upgrade, or `bootstrap.sh` again on
  each): it lets containers resolve the new addresses. Until every node is
  upgraded, databases keep the address they have. The upgrade restarts the
  Nomad agent on each node; apps and databases keep running.
- Nodes need systemd-resolved (Ubuntu and most Debian cloud images have it).
  Without it everything works as before.

### Added

- **One address for databases with replicas** (PostgreSQL, MySQL, MariaDB):
  apps are no longer restarted when another server becomes the primary, by
  hand or after a machine failed; they reconnect. New databases have it from
  the start, existing ones get it with the next change that restarts them,
  which redeploys their apps once. Nothing to set. See [Stable
  address](https://flotila.dev/guide/database-replicas#stable-address)
  (#972).
- The connection pooler holds queries that wait for a connection while the
  primary changes; apps still need to retry the ones that fail.
- Links that read from a replica are led to the primary while no replica
  runs.

### Fixed

- A database whose project, environment and name are too long together is
  refused with a clear message when it is saved.
- **Template registries with many templates refresh**: the files are
  downloaded eight at a time instead of one by one, and a closed page or a
  proxy's timeout no longer stops the refresh (`context canceled`).
- **Templates › Use… without a project** asks for the first project and
  environment instead of showing an empty list.

## [0.82.0] - 2026-12-29

Services that size themselves, and shorter project settings.

### Breaking / action needed

- Nothing to do.

### Added

- **Services that adjust their own size**: set bounds and flotila raises the
  memory when an instance runs out of it, fits memory and CPU to the use at
  most once a day, and undoes a smaller size that fails. Off unless you turn
  it on. See [Automatic
  sizes](https://flotila.dev/guide/rightsizing#automatic-sizes).
- **To do lists what is broken**: apps and add-ons with a firing alert (down,
  crash loop, errors), with a button to Diagnose.

### Changed

- **Shorter project settings**: a section shows only the features the project
  uses and lists the others under *More features*. Links and the command
  palette still open every card. See [Project
  settings](https://flotila.dev/guide/ui#project-settings).

### Fixed

- **Forms no longer empty themselves.** New uptime checks, digests, secret
  reminders, protected environments and other project settings lost what you
  had typed when the page refreshed its data, every 10 seconds.
- Diagnose said that every instance passes its health check while a deploy
  still waited for one. It now says which service has not passed and offers
  the image's port right away, not only once the deploy failed.

## [0.81.0] - 2026-12-29

Simpler pages, and one list of what to do next.

### Breaking / action needed

- Nothing to do.

### Added

- **To do on the Overview**: failing health checks, approvals and incidents
  waiting for you, services that need more memory or CPU, stale secrets and
  available updates in one list, each with a button. `GET /api/todo`. See
  [To do](https://flotila.dev/guide/ui#to-do).
- **flotila suggests moving a database** off a node whose disk fills up or
  that takes no new work, to a node with room. The *Drain* dialog lists the
  add-ons that would stop, with a link to move each first.
- **Fixes in Diagnose**: a button raises the memory or CPU, sets the port the
  image listens on, or undoes the change that failed to deploy. See [Diagnose
  an app](https://flotila.dev/guide/troubleshooting#diagnose-an-app).
- **Change size and domains in place**: on an app's Overview, without
  opening the form.

### Changed

- **New add-ons and git apps tell you about updates.** *Minor version updates*
  and *Base image updates* start as *Notify* in the forms, `flotila init` and
  `flotila addon create`; nothing updates by itself. Existing ones, the API
  and `flotila.yaml` keep their setting.
- **A short form for a new app.** It asks for the source, name, port,
  domains, size, add-ons and variables; *Show all settings* opens the rest.
  Port, volumes and health check come from the image, and the port, stack
  and expected database from a git repository. See [App and database
  forms](https://flotila.dev/guide/ui#app-and-database-forms).
- **Fewer tabs.** An app's page has six tabs instead of up to 17 (Overview,
  Deploys, Logs, Metrics, Run, Settings) and a database's five instead of
  up to eight; the open tab lists its pages in a second row. Every page
  keeps its address. See [The app page](https://flotila.dev/guide/ui#the-app-page).

## [0.80.0] - 2026-12-29

Databases move between machines.

### Breaking / action needed

- Nothing to do.

### Added

- **Move a database** (#977): *⋯ → Move…* on a postgres, mysql, mariadb or
  mongodb database, `flotila addon move` and `POST /api/addons/{id}/move`
  take it to another node or node pool while it keeps working. A database
  with one server gets a temporary replica for the time of the move; one
  with replicas moves server by server. See [Move a
  database](https://flotila.dev/guide/placement#move-a-database).

### Fixed

- A postgres database whose replicas were removed kept their replication
  slots, which held back its WAL without a limit. The slots are dropped now,
  also those left from before.

## [0.79.0] - 2026-12-29

A steadier home for databases.

### Breaking / action needed

- **Databases and autoscaling.** New databases and volumes no longer go to
  servers an autoscaling group made; without a ready node of your own in the
  pool the save is refused. If a group's servers are all you have, tick
  *Allow databases and volumes* in it (`allow_volumes`). Existing data stays
  where it is.
- **Databases come first.** The upgrade turns on Nomad's preemption for
  service jobs: when a database has no room on the node its data is on, app
  instances there move to other nodes. See
  [Databases come first](https://flotila.dev/guide/placement#databases-come-first)
  for how to turn it off.

### Added

- **A pool for databases.** *Cluster → Capacity → New databases go to* sends
  new databases to a node pool of their own. See
  [A pool for databases](https://flotila.dev/guide/placement#a-pool-for-databases).
- **Policy: databases must have replicas.** The guardrail rule `replicas`
  refuses or warns about a PostgreSQL, MySQL, MariaDB or MongoDB add-on that
  runs as one server.

### Fixed

- `flotila export` left out a database's node pool, and a major version
  upgrade or point-in-time recovery put the new database into the default
  pool instead of the pool of the original.

## [0.78.0] - 2026-12-29

Highly available MongoDB.

### Breaking / action needed

- Nothing. MongoDB add-ons without replicas are not touched.

### Added

- **MongoDB replica sets** (#968): `"replicas": 2`, or *Highly available* in
  the form, runs a MongoDB add-on as three servers on three nodes that elect
  a new primary by themselves when a machine is lost. An existing database
  becomes one with a single restart. Transactions and change streams work
  there too. See
  [MongoDB replica sets](https://flotila.dev/guide/database-replicas#mongodb-replica-sets).

### Changed

- The Connect dialog's MongoDB URLs for `flotila proxy` have
  `directConnection=true`, which a replica set needs through a tunnel.

### Fixed

- **Backups after a killed run.** A backup stopped together with its machine
  left a lock in the repository, and from then on the backups of *every*
  database were reported as failed (the data was stored, old backups were
  not removed), and a restore could be refused. Jobs now remove stale locks
  themselves. Backups that run at the same time wait for each other instead
  of failing.
- **Apps stay up while their database restarts** (#972). A database without
  replicas that restarted in place took its apps with it: they were restarted
  without `DATABASE_URL` and once more with it. They now keep the address and
  reconnect. An app gets this with its next deploy.

## [0.77.0] - 2026-12-29

Databases stay up during node maintenance, and sleeping apps wake faster.

### Breaking / action needed

- Nothing for clusters upgraded from the Cluster page. Otherwise update the
  edge on the Components page to get the faster routing changes.

### Added

- **Node maintenance and drains** no longer take down a Postgres, MySQL or
  MariaDB add-on with replicas and `failover`: a replica on another node that
  kept up is promoted as soon as the primary's node is drained. Before, the
  database was away for the whole window (27 s in our test instead of 6
  minutes).

### Changed

- **High availability** has its own card in the add-on form (one server, or a
  replica that takes over by itself) instead of a folded group, and the page
  of a Postgres, MySQL or MariaDB add-on on one server links to it.
- A sleeping app that starts quickly answers in about half the time: its
  health is checked every 2 s (unless `health.interval` is set) from its next
  deploy on.
- The edge applies changes of instances after 2 s instead of 5 s.
- WebSockets (also terminals and `flotila proxy`) stay open when the edge's
  routes change: any app's deploy, sleep or wake closed those of all apps.
- A backup repository's S3 address without a bucket is refused when it is
  saved, with what to add, instead of failing in the test afterwards.

## [0.76.0] - 2026-12-29

Automatic failover for MySQL and MariaDB.

### Breaking / action needed

- **MySQL and MariaDB with replicas**: after the upgrade save each such
  database once (Edit → Save; its members restart), then **Resync** every
  replica on the database page. Replicas copied by earlier releases may lack
  the users of apps with their own database user (see Fixed).

- **Sleeping apps** (`sleep_after`): an upgrade from the Cluster page also
  updates the edge; otherwise update it on the Components page. Until then
  every app that falls asleep or wakes restarts Caddy on each edge node.

### Added

- `failover` for MySQL and MariaDB with replicas, as for Postgres: when the
  primary's node has been down for `after_seconds`, the replica that received
  the most transactions is promoted. In the form, the API, `flotila.yaml` and
  Terraform.

### Fixed

- An app falling asleep or waking **restarted Caddy on every edge node**,
  which dropped the open connections of all apps for a moment. The edge
  reloads its configuration now, without a break.
- A MySQL or MariaDB replica that was copied after apps got a database user of
  their own (a new replica, a former primary, a resync) did not have those
  users. After a promote the apps could not sign in, and any change of such a
  user, a password rotation included, stopped the replication. The copy now
  brings the users, their passwords and rights.
- Promoting a MariaDB replica whose old primary's machine is dead took up to
  a minute longer than needed: the replica kept trying to connect to it.
- A former primary that is copying the data no longer shows as a second
  primary on the database page.
- A command written as a YAML block (`- |`) ends with a newline, which Docker
  refused: the service never started. It runs now.
- A container setting Docker refuses is explained as such, no longer as an
  image that could not be pulled.

## [0.75.5] - 2026-12-28

Network isolation between projects also holds on one machine.

### Breaking / action needed

- If you use **network isolation**, upgrade every node (an upgrade from the
  Cluster page does it; otherwise run `bootstrap.sh` of this release on each
  one). Until then the Cluster page lists the nodes with the old agent, and
  containers on them can reach other projects' containers on the same node.

### Security

- With network isolation on *Enforce*, a container could still connect to
  another project's apps and databases **running on the same node**, through
  the node's address or the container's own. Only connections between nodes
  were blocked. Both ways are checked now, and counted in *Audit*.

### Fixed

- The node agent could stop following **network isolation** changes after it
  was restarted (`bootstrap.sh` does it when the agent changed): the node
  kept its old rules until the next restart, whatever the setting said.
- About one in a hundred **commands in a running instance** never started,
  yet was reported as done with exit code 0 and no output: `flotila exec --
  CMD`, `flotila cp` uploads, the SQL console, and what flotila runs in a
  database itself (users, password rotation, maintenance). flotila now
  notices and runs such a command again, never twice.

## [0.75.4] - 2026-12-28

Losing one server no longer restarts what runs on healthy machines.

### Breaking / action needed

- The heartbeat fix below is in the nodes' configuration. An upgrade from
  the Cluster page writes it on every node; if you upgrade by hand, run
  `bootstrap.sh` of this release on every node, one after another (servers
  first).

### Fixed

- When a **server dies**, Nomad no longer takes a healthy node for lost
  too. A node whose heartbeats went through the dead server needed up to 40
  seconds to notice, the other servers waited 20: everything on that node
  was stopped and started again.
- A database with automatic **failover** stops itself after 40 seconds
  without the servers instead of 20, for the same reason. Existing
  databases get it with their next save.
- The Components page no longer shows the **edge** as degraded after an
  instance failed and was replaced on its node.

## [0.75.3] - 2026-12-28

Canary deploys behave when a machine is lost in the middle of one.

### Breaking / action needed

- An app with a canary service and `auto_promote_seconds` next to rolling
  services now promotes by itself, as documented. A version that has been
  waiting is promoted right after the upgrade: abort it first if you do not
  want it.

### Fixed

- **Automatic promotion** works for an app that also has services without
  a canary (a worker): these held the promotion back forever.
- After a canary is aborted, the return to the stable version finishes by
  itself. It could wait for a promotion as if it were a new version, and
  aborting that put the rejected version back into the app's settings.
- Only alerts about how the app runs abort an automatic promotion, not for
  example a job changed by hand.
- Nomad going back to an earlier version right after an upgrade of flotila
  is no longer reported as a **job changed outside flotila**.

## [0.75.2] - 2026-12-28

One more fix from repeating the outage tests on 0.75.1.

### Breaking / action needed

- Nothing to do beyond the usual upgrade.

### Fixed

- An app built from **git** stays on the version that runs after its canary
  is aborted or its [verification](https://flotila.dev/guide/verification)
  fails: the build that was just rejected was deployed again. After a failed
  verification the release command does not run again for the old image.

## [0.75.1] - 2026-12-28

Fixes found by crashing the machines of a real cluster one after another.

### Breaking / action needed

- The first upgrade registers the build registry's job once more. If the
  images an app runs were lost in an earlier outage of the registry's
  machine, build that app again.

### Fixed

- After more machines join, one of the two **control plane** replicas moves
  off the first machine by itself. Until now both stayed there, and losing
  that machine took the UI with it until Nomad started them elsewhere.
- The preflight of `bootstrap.sh` warns when the domain already points at
  servers that are not in the cluster yet: Let's Encrypt may check any of
  them and stops issuing the certificate after five failures.
- The **build registry** keeps its images when its machine goes down and
  comes back. Nomad used to start an empty one there. An installed registry
  gets this with the upgrade.
- An app with a **release command** and a canary deploy no longer redeploys
  in a loop after the canary was aborted: aborting puts back the version
  that runs.
- **Automatic promotion** ignores alerts that were firing before the
  deployment, and the *Service down* alert does not count instances a
  staged version adds only after its promotion.
- A plan of `flotila.yaml` names unknown settings at any depth
  (`failover.after`), not only at the top.

## [0.75.0] - 2026-12-28

A lost machine no longer takes the build registry with it, and a cluster may
mix x86 and ARM machines.

### Breaking / action needed

- Before you add the first machine of another architecture (ARM to x86, or
  the reverse), deploy your apps once more: that keeps them on the machines
  their images were built for.
- In a cluster of more than one machine the health check *Build registry*
  now warns while the registry is bound to one of them. Builds work as
  before.

### Added

- The build registry can **survive a machine failure**: with its images in
  an S3 bucket and a domain, Nomad starts it on another machine. flotila
  copies the images from the disk and deploys the apps built here again
  under the new name, without new builds.

### Changed

- Saving other storage or another domain for an installed build registry
  applies at once, no reinstall needed. Images on its disk are copied to a
  new bucket.
- **Show N more pages** at the end of the sidebar shows the pages that are
  not set up or empty yet, instead of only saying they are in the search.

### Fixed

- In a cluster of **x86 and ARM machines** an app no longer starts on a
  machine its image was not built for. Builds without `source.platforms`
  run on the architecture the app's volumes and node pool need. Apps get
  this with their next deploy.
- `bootstrap.sh --join-command` (and other runs that end early) no longer
  finish with `curl: (23) Failure writing output to destination`. The message
  was harmless: the printed command worked.

## [0.74.0] - 2026-12-28

Adding a machine no longer asks you to know what a server and a client are.

### Breaking / action needed

- An autoscaling group no longer shrinks below the servers that hold data.
  Its page shows them; move or delete the data to let them go.

### Added

- **Add node** asks what the machine is for: *Survive a failure* (it joins as
  a server) or *More capacity* (a client), and starts with the one the
  cluster needs (#946).
- While a cluster has fewer than three servers, the Cluster page says what
  losing a machine would stop and how many more to add.
- `bootstrap.sh` prints what a joining machine becomes and why.

### Fixed

- Cluster autoscaling could remove a server that held a database's or a
  service's volume, and the data with it. Servers with volumes are now never
  removed, not even when they are down, and new volumes prefer nodes
  autoscaling did not make (#948).

## [0.73.0] - 2026-12-28

flotila was installed on a new 4 GB ARM server and used there from the first
sign-in to a restored backup. This release fixes what got in the way.

### Breaking / action needed

- Run `bootstrap.sh` again to upgrade (as usual): it also updates the control
  plane's ACL policy, without which the backup repository cannot be removed.
- Backup, restore, drill, scan and build jobs reserve less memory than they
  may use (a backup 256 MB, up to 512). They now start on nodes where they
  used to wait; a node whose memory is really used up can hit its limit
  during one. The backup jobs are registered again after the upgrade.
- Deleting an app or add-on, or turning its backups off, also stops its
  backup and cron runs in progress.
- `flotila plan`, `apply` and `export` refuse flags that did nothing there.

### Added

- `bootstrap.sh` supports Ubuntu 26.04.
- A build, backup or restore that waits because no node has room says so, with
  what it needs: on the Builds tab, the database page, in `flotila builds` and
  `flotila deploy -wait`.
- `-p` and `-e` for `flotila import`, `-p` for `flotila export` and
  `flotila trash`; `flotila import compose FILE`.

### Fixed

- Git builds never started on a 4 GB server: they asked for 2 GB of free
  memory. A build now reserves what the emptiest node has (at least 256 MB)
  and may still use 2 GB. The demo app fits such a server too.
- A new database or app with a volume could stay down for good: its job was
  registered before the node had reported the volume.
- The last lines of a short run (release command, cron entry, one-off run,
  build, backup) were cut off or missing. A command that runs without a shell
  can still lose them.
- A running backup of a deleted database held its memory for good.
- `domains: [auto]` in `flotila.yaml` was refused by plan and apply.
- The backup repository could not be removed (403).
- A build stopped for a newer one was reported as succeeded, and one replaced
  before it started stayed queued forever.
- `bootstrap.sh` waits until the new version has taken over before it prints
  the health checks, and says when it did not start.
- A new cluster no longer has an empty project `default`, which hid the
  first-run screens.
- A domain whose app does not run yet no longer fails the *Certificates*
  health check.
- An invalid pattern in the deploy hook and inbound alert forms, reported by
  current browsers.

## [0.72.0] - 2026-12-27

Every page of the UI was walked in a browser against a live cluster with a
crashing app. This release fixes what that showed (#942).

### Breaking / action needed

- `GET /api/usage` and `flotila top` report a service with too few running
  instances as `degraded` or `down`; before, its status stayed `running`. A
  script that compares the status with `running` now sees the problem.

### Added

- The Logs tab offers failed instances too, and `flotila logs` prints the last
  output of the newest instance when none runs, so an app that crashes at the
  start can be read without central logs.

### Fixed

- About 130 missing spaces in the UI's texts ("3 min agoby root").
- The Users page's rate limits card broke on a cluster that had refused no
  request yet.
- A failed instance is shown as *Failed*, not *Stopped*. Diagnose no longer
  says that health checks pass when no instance runs.
- A failed cron run shows its exit code instead of "Policy allows no restarts".
- A value of the wrong type in a file or request is explained:
  `services[0].command: want a list like ["npm", "start"], got text`.
- Pages that need a component which is not installed name it and link to the
  Components page. The backup schedule fields say that times are in UTC.

## [0.71.0] - 2026-12-27

Databases made from the command line are backed up like those made in the UI,
and the CLI can wait for a backup or open a shell in a database.

### Breaking / action needed

- `flotila addon create`, `flotila init` and the deploy button now turn on
  daily backups (03:00 UTC, kept 14 days) for kinds that have them; use
  `flotila addon create -backup off` for a database that needs none. Add-ons
  that exist are not changed: the *Backups* health check lists databases
  without backups.
- `flotila deploy` of an image app without `-image` deploys the same image
  again instead of failing with an error.

### Added

- `flotila addon create -backup CRON|off`, with a warning when the cluster has
  no backup repository (#940).
- `flotila addon backup -wait` returns when the backup ended, with status 1
  when it failed.
- `flotila addon exec DB [-- CMD]`: a shell or a command in a database's
  container.

### Fixed

- The *Backups* health check no longer fails because of an old repository test
  once a backup made after it has succeeded.

## [0.70.1] - 2026-12-27

Fixes only. Upgrade if you run ClickHouse or Qdrant: their backups could not
be restored.

### Breaking / action needed

- Qdrant: a restore before this release was reported as succeeded and restored
  nothing. If you relied on one, run it again. The backups themselves are
  complete, for ClickHouse too: nothing has to be backed up again.

### Fixed

- Restoring a ClickHouse backup failed before it started, and restoring a
  Qdrant backup did nothing. Restore drills and filling another database from
  a backup had the same problem (#938).

## [0.70.0] - 2026-12-27

### Breaking / action needed

- Nothing to do. `flotila exec -- CMD` needs both the CLI and the control
  plane of this release: `flotila upgrade` updates the CLI.

### Added

- `flotila exec -- CMD ARGS...` runs one command in a running instance and
  passes on its exit status. In a pipe or a script it gets no terminal: stdin
  is passed to it and stderr stays apart. The command is in the audit log
  (#936).

### Fixed

- `flotila cp` and the file downloads in the terminal failed with "unexpected
  EOF" on files over about a megabyte, and a big answer of the SQL console or
  a database's insights could lose its end: Nomad drops the end of a command's
  output when the command finishes (#936).
- *Re-render now* on the Components page, and the platform jobs' re-render
  after an upgrade, no longer wait up to 10 minutes after an earlier finished
  run ("another replica is re-rendering") (#936).

## [0.69.0] - 2026-12-27

Upgrade if you build apps with Railpack and run commands of more than one
word in them: only the first word ran.

### Breaking / action needed

- Apps built with Railpack (no Dockerfile): a release command, cron entry,
  service command, one-off run or init task of several words, like
  `node migrate.js`, ran as its first word alone and could end as a success.
  After the upgrade deploy these apps again, and check that their migrations
  and scheduled jobs did what they should. Apps with a Dockerfile are not
  affected, unless its entrypoint is a shell with `-c`. While the build
  registry does not answer, saving an app with such a command can be refused:
  flotila has to read how its image starts.
- With Nomad 2 every build so far left an unused Docker volume of 1-2 GB on
  its node. New builds clean up after themselves; the old volumes stay. List
  them on each node with `docker volume ls -f dangling=true`. If nothing but
  flotila uses Docker there, `docker volume prune` removes them: it takes only
  unnamed volumes no container uses, and flotila keeps no data in those.
- `flotila deploy -dir` of a directory outside git now leaves out what its
  `.gitignore` excludes. Before, it uploaded everything, `.env` too: rotate
  secrets that got into an image that way.

### Added

- `flotila nodes` lists the cluster's nodes: state, roles, pool, reserved CPU
  and memory (#934).
- `flotila apps create -repo URL [-ref REF] [-path DIR]` creates an app built
  from a repository without a file (#934).

### Fixed

- Commands of several words in images whose entrypoint is a shell with `-c`
  run whole (#934).
- Builds leave no volumes behind on Nomad 2 (#934).
- `flotila deploy -wait` no longer reports the failed release of an older
  image as the new build's failure (#934).
- A failed build whose log is gone from its node says so and points at the
  node's disk (#934).

## [0.68.2] - 2026-12-27

Fixes only. Upgrade if you run MySQL or MariaDB, above all MySQL with
replicas: it had no backups.

### Breaking / action needed

- MySQL with replicas: the first backup runs at the next scheduled time after
  the upgrade. Run `flotila addon backup DB` to have one now, and check it
  with `flotila addon backups DB`.
- Text with diacritics written to MySQL through the SQL console or by a
  masking rule before this release was stored damaged. What your apps wrote is
  not affected.

### Fixed

- Every backup, dump and major version upgrade of a MySQL database with
  replicas failed ("Access denied; you need (at least one of) the RELOAD or
  FLUSH_TABLES privilege(s)"). Backup jobs are updated on their own after the
  upgrade (#932).
- The SQL console, insights, masking and restore drills talk UTF-8 (`utf8mb4`)
  to MySQL and MariaDB. MySQL used to get latin1, which damaged text with
  diacritics; MariaDB lost emoji (#932).
- `POST /api/addons/{id}/pitr` without a `target_time` answers without one,
  not with the year 1.

## [0.68.1] - 2026-12-27

Fixes only. Upgrade if you build apps from a git repository.

### Breaking / action needed

Nothing: upgrade as usual.

### Fixed

- A build that clones a git repository failed before it started ("failed to
  parse config"): Nomad read the shell syntax of the build script as its own
  template. Releases since 0.4.0 have this; builds of uploaded directories
  worked.
- A service's command or entrypoint with `%{`, such as `curl -w
  '%{http_code}'`, no longer keeps the service from starting.
- A deploy whose settings Nomad refuses is explained with Nomad's reason; it
  used to say nothing.
- PostgreSQL replicas that have applied everything show a lag of 0 while the
  primary is idle, not the time since the last transaction.

## [0.68.0] - 2026-12-27

PostgreSQL 18, and backups from the CLI: what running flotila by hand found.

### Breaking / action needed

- `PATCH /api/apps/{id}` answers 422 for a field that an app, a service or a
  cron entry does not have; it used to answer 200 and ignore it (#924).
- PostgreSQL 18 databases created with an earlier release never started: save
  them again after the upgrade, or delete them and repeat the upgrade to 18
  (#927).

### Added

- `flotila addon backups DB` lists a database's snapshots, and `flotila addon
  restore DB SNAPSHOT -all` restores a whole backup (#927).

### Changed

- `flotila deploy -wait` says why new instances fail (an image that does not
  exist, a crash) while the rollout still tries, not only at the end; so does
  `flotila ui` (#924).
- `flotila plan` notes fields it does not know in apps and add-ons (#924).

### Fixed

- PostgreSQL 18 databases start: their images refused the volume at the place
  older versions keep the data, so new databases and upgrades to 18 never came
  up (#927).
- A major version upgrade whose new database cannot start fails with the reason
  and the end of its log instead of waiting for two hours (#927).
- `flotila addon list` shows a database whose server does not run as `down`
  (#927).
- `flotila addon connect` says when `psql` or `mysql` is not installed (#927).
- `flotila ui` says when an image has no shell instead of returning to the
  list without a word (#924).
- Route summaries in `flotila api -list` and the OpenAPI description read
  "Get add-on", not "Get d b" (#924).

## [0.67.0] - 2026-12-27

A terminal UI, and help that fits on a screen.

### Breaking / action needed

- Nothing for the cluster. `flotila rollback` on an app that runs an image
  used to fail; it now deploys the image it ran before (#919).

### Added

- `flotila ui`: projects, environments, apps and add-ons live in the
  terminal. By key: details, logs, a shell, deploy, rollback, open in the
  browser. Deploy and rollback ask first (#907).
- `flotila rollback` and `r` in `flotila ui` work for apps that run an
  image: back to the image of the newest earlier deploy with another one.
  Other settings stay as they are (#919).

### Changed

- `flotila help` is a short overview in groups; `flotila help COMMAND` or
  `COMMAND -h` shows usage, flags and examples, `flotila help environment`
  the environment variables, app names and exit codes (#917).
- A mistake prints one line, the usage and where the help is, and a
  mistyped command suggests the closest one (#917).

### Fixed

- Shell completion of `tokens -scope` offered the old name `db` instead of
  `addons` (#917).

## [0.66.0] - 2026-12-27

The CLI can do what the UI does: every API route, records in your editor,
overviews, and JSON for scripts.

### Breaking / action needed

- CLI exit codes: 0 done, 1 failed, 2 wrong usage, 3 waiting for an
  approval. `flotila apply`, `promote` and `apps bulk` used to exit 0 when
  a change only waits for an approval: a CI job that should go on then has
  to accept 3 (#905).
- An unknown command is an error (exit 2). It used to start the server;
  without arguments the binary still does (#905).
- With `-json`, text for a person goes to stderr (#905).

### Added

- `flotila api [METHOD] /api/PATH` calls any API route with the CLI's
  server and token (`-d JSON|@FILE|-`, `-H`, `-i`); `flotila api -list
  TEXT` finds routes. It only calls the configured server (#903).
- `list`, `create`, `edit` and `delete` for `flotila apps`, `addon` and
  `projects`. `edit` opens the record as YAML in `$EDITOR`, shows the plan
  and asks; stored env values stay hidden and kept, and a refused or
  conflicting save opens the file again with the reason (#904).
- `flotila deploys`, `domains`, `alerts`, `incidents` (`ack`, `resolve`),
  `costs` and `metrics` (#906).
- `-json` on every command that reads or changes something; `logs -json`
  prints one object per line (#905).

### Fixed

- `flotila apply` and GitOps clear a project's `protected`, `freezes` and
  `policies` when the file empties them; the plan used to show the change
  every time and nothing happened (#913).
- Show as code keeps an env variable named `token` (#913).

## [0.65.0] - 2026-12-27

What an app links to is now called an **add-on**: databases, but also S3,
NATS, RabbitMQ, Redpanda, Meilisearch and Qdrant.

### Breaking / action needed

- "Database" is renamed to "add-on" in everything public (#902):
  - API: `/api/dbs/...` is `/api/addons/...`, `/api/db-params/{kind}` is
    `/api/addon-params/{kind}`; answers say `addon`, `addons` and
    `addon_kind`, and the kind of such a record is `addon`. The old paths
    are gone: change scripts that call them.
  - `flotila.yaml` and app specs: `addons: [{addon: main}]`, also in
    `depends_on`, `autoscale.metric.queue`, `previews.data`, dashboard
    panels and quotas. The old keys are still read, only the new ones are
    written.
  - CLI: `flotila db ...` is `flotila addon ...`. Upgrade the CLI together
    with the server (`flotila upgrade`): an older one calls the old paths.
  - Terraform: `flotila_database` is `flotila_addon` (resource and data
    source), `flotila_database_user` is `flotila_addon_user`, an app's
    `databases` is `addons`. Move existing state with `terraform state rm`
    and `terraform import`.
  - MCP tools are `list_addons`, `addon_schema`, `addon_explain` and
    `addon_saved_query`. The token scope `db` is `addons`; existing tokens
    and CI rules keep working.
- The data moves to schema v5: a backup is made first, and replicas still
  on 0.64 are read-only until they are upgraded (they do not know the new
  keys). To go back to 0.64, deploy it and restore that backup as in
  [Upgrading](https://flotila.dev/guide/upgrading).
- App approvals waiting during the upgrade may show as stale and need
  `force`; database deletes waiting for a second admin have to be asked
  for again. `#/dbs/...` links in messages already sent no longer open.
- Unchanged: job names, IDs, volumes, backups, env names such as
  `DATABASE_URL`, and the `db_*` events and alerts.

### Added

- Index advice has a Create index button for the project's admin: the
  server builds `CREATE INDEX CONCURRENTLY` from the checked table and
  columns, `POST /api/addons/{id}/insights/indexes/advice/create` (#897).
- Terraform: a service's `cache` and `geo`, an app's `env_schema`, a
  project's `costs.anomalies` (#898).
- The UI calls the group "Add-ons" and names each record by what it is, a
  database or a service (#896, #902).

### Fixed

- An empty `env_schema` counted as a change, so a token without the `env`
  scope got a 403 on every apply (#898).

## [0.64.0] - 2026-12-26

Catch a cost jump the same day, prove volume backups restore, and put a
dashboard on the office TV.

### Breaking / action needed

- Alert events carry `alert` (the condition's key) and `silenced` when
  set; old events and the hash chain are unchanged.
- `GET /api/events?type=alerts` now returns every alert kind.

### Added

- Cost anomalies: the cost of the last 24 hours against the median of the
  14 days before, per project, app and database (daily samples kept 16
  days); above 1.5x and the project's `costs.anomalies.min_daily` it
  raises `cost_anomaly` with the cause (new, instances, resources),
  resolved when back to normal; Anomalies on the Cost estimate card,
  `GET /api/projects/{p}/cost-anomalies` (#876).
- Restore drills for app volume backups: `backup.drill.schedule` or Run
  drill now restores each service's latest snapshot into a scratch
  directory in flotila-system and checks file count and size against the
  snapshot; results like database drills, `drill_failed`, Restore drills
  card on the Backups tab, `GET/POST /api/apps/{id}/drills` (#877).
- TV mode for dashboards: `#/tv/<project>/<dashboard>` full screen, dark,
  large type, a clock and the project's firing alerts, auto refresh,
  `?rotate=a,b&every=30s`; a TV mode button on the dashboard page (#873).

## [0.63.0] - 2026-12-26

Say what an app needs and what a deploy changed, and see its exceptions
from OpenTelemetry next to the ones in its logs.

### Breaking / action needed

- An app with an `env_schema` refuses a save (422) that drops a
  `required` key it had; changing `env_schema` with an API token needs the
  `env` scope.
- Error groups now record their `sources`; older groups show as `logs`.

### Added

- Env schema per app: `env_schema` KEY -> `required`, `type` (string,
  int, bool, url, email, enum, regexp), `enum`, `pattern`, `description`;
  checked on every save against the app's own, service, group and link
  keys, problems as `warnings` with key and problem only (secrets checked
  for presence only), listed on the env card, carried by export and plan
  (#872).
- Release notes per deploy: `GET/PUT /api/apps/{id}/deploys/{seq}/notes`
  generates Markdown from the commits since the previous deploy (grouped
  Features / Fixes / Other) and the settings it changed (names, never
  values), or keeps a deployer's own text; Release notes in the Deploys
  tab (#874).
- Error groups from OpenTelemetry: while tracing runs, spans' `exception`
  events join the same error groups as log errors (one group for the same
  exception from both), with a link to the trace and the group's sources
  on the Errors tab (#888).

## [0.62.0] - 2026-12-26

At the edge and in the database: cache responses, keep countries out, and
find the index a slow query is missing.

### Breaking / action needed

- The edge image moves to `2.11-7` (Souin cache and MaxMind geolocation
  modules). Edge caching needs at least `2.11-6` and country rules
  `2.11-7`; until the edge job runs that image, turning them on is
  refused (422). Re-run the edge component update on the Components page.
- Re-running `install.sh` registers the edge job without the country
  database: services with an `allow` list then refuse everyone until the
  database is set again on the Edge page.
- The SQL console's read-only role (`flotila_console`) is granted
  `pg_read_all_stats` on postgres, so console reads see every role's
  statement texts (as the query insights already show deployers).

### Added

- HTTP caching at the edge: a web service's `cache` (`ttl`, `exclude`
  paths) caches GET/HEAD responses without cookies or authorization,
  honours the app's `Cache-Control`, never stores responses that set a
  cookie, `X-Flotila-Cache: HIT|MISS|BYPASS`; every deploy starts with an
  empty cache; the edge job's `cache_mb` sizes the store (#866).
- Country rules per web service: `geo` `allow` or `deny` lists of ISO
  country codes answered with 403 at the edge, before the cache; the
  country database (e.g. DB-IP Lite, CC BY 4.0) is fetched by the edge
  job from a URL and sha256 set on the Edge page (#867).
- Postgres missing index advice: `GET /api/dbs/{id}/insights/indexes/advice`
  plans the heaviest statements (EXPLAIN only, as the read-only console
  role) and suggests `CREATE INDEX CONCURRENTLY` for filtered sequential
  scans not covered by an existing index; Index advice card under
  Insights (#871).

## [0.61.0] - 2026-12-26

Less to remember: secrets rotate on their own, a bad deploy rolls itself
back when its alerts fire, and cron jobs run in order.

### Breaking / action needed

- Channels on the default events now also get `deploy_rolled_back`
  (a deploy rolled back by its alert watch); unsubscribe it in the
  channel's events if you do not want it.
- Changing a cron entry between a schedule and `after` only replaces its
  Nomad job (periodic vs. parameterized): a run in progress stops.

### Added

- Scheduled rotation of generated secrets: a project's
  `secrets.auto_rotate` rules (key patterns, `every_days`, optional
  environments and format) rotate due keys through the same gated env
  rotation as by hand, as `rotation:<project>`; protected environments
  ask for approval, freezes, lockdown and archived projects hold it,
  `secret_rotation_failed` on errors, the next rotation on the env card
  (#863).
- Roll back a deploy when its alerts fire: a service's `verify.alerts`
  (`window`, alert `kinds` or rule names, `action` rollback or notify)
  watches alerts about the app after the deployment is healthy and rolls
  back through deploy verification; a `verify` without `path` watches
  alerts only, so workers can use it (#864).
- Cron job chains: a cron entry's `after` runs it once per finished run
  of other entries of the app (`on` success, failure or always), cycles
  and deep chains refused, paused/archived apps and lockdown skip it
  with `cron_chain_skipped`; chains on the Cron tab (#865).

## [0.60.0] - 2026-12-26

Work together where you already talk: share a frozen view, approve from
Slack, and keep the why next to the deploy.

### Breaking / action needed

- Incident notes now show in the incident's comment thread on the
  Incident page instead of the timeline; the notes API is unchanged, and
  any viewer of the project may comment.
- The hardening settings record is written item by item; nothing to do,
  but a record edited by hand keeps its other items now.

### Added

- Share links: a frozen, masked snapshot of a log search (up to 1000
  lines), a trace, a deploy diff or an error group at `/s/<token>`, made
  on the server with the caller's access, 1 hour to 7 days, for signed-in
  project members by default; public links only with the hardening
  setting `public_shares`; revoke, lists with view counts,
  `share_created`/`share_revoked` events, `flotila share` (#836).
- Approve, reject and acknowledge from Slack: a Slack channel with its
  app's signing secret gets buttons on approval requests and on-call
  pages; clicks are verified (signature, 5-minute window, replays refused
  on every replica) and run as the linked flotila user with all the
  usual rules; users link with a one-time code from the Account page
  (`/flotila link CODE`) or, when enabled, a matching SSO email (#837).
- Comments with @mentions on deploys, builds, approvals and incidents:
  Markdown without HTML, edit your own, admins delete any; `@user` and
  `@team` notify through personal notification settings, only people who
  can see the project; `comment_added` event, `flotila comment` (#838).

## [0.59.0] - 2026-12-26

Easier every day: install the UI on a phone, pick a size instead of
megahertz, keep the queries you run again and again, and see every
feature on one page.

### Breaking / action needed

- MySQL and MariaDB databases: the SQL console's read-only user gets
  `SELECT` on a few `performance_schema` tables (index usage, lock waits,
  MariaDB statement summaries) for the built-in saved queries; never
  statement texts.
- The UI registers a service worker. It caches only the UI's own files
  and never API responses; a binary built without the UI removes it again.

### Added

- Installable UI: a web app manifest and a service worker that caches the
  app shell and shows an offline page when the network is down; a new
  release asks to "Reload to update"; Install as an app on the Account
  page; phone layouts of incidents, on-call and approvals fixed (#833).
- Size presets: named CPU/memory sizes (xs-xl by default) set by cluster
  admins, per project allow lists and own sizes, each with its monthly
  cost and how many still fit the quota; a size picker in the app and
  database forms (records keep the numbers), right-sizing names the
  nearest size, a policy's `sizes`, `flotila apps scale -size`, compose
  import rounding up to sizes on request (#834).
- Saved queries in the SQL console: own or shared per project, for one
  database or every one of its kind, typed `:name` parameters printed as
  safe literals, run through the console's roles and audit; a built-in
  read-only library per kind (largest tables, locks, slow queries,
  replication, index usage); CSV download; `flotila db query -saved`,
  MCP `db_saved_query` (#835).
- A features page on flotila.dev (https://flotila.dev/features): every
  area with screenshots from the demo data, regenerated by
  `docs/brand/screenshots.mjs --showcase` (#855).

### Fixed

- Diagnose findings and the crash loop alert print durations people read
  (`2 days`, `15m`) instead of `52h0m0s`; missing spaces on the Security
  page and in error groups.
- Deleting a project removes its size preset overrides.

## [0.58.0] - 2026-12-26

A faster loop from laptop to cluster: a CLI that updates itself, deploys
on every save and builds from any git server over SSH.

### Breaking / action needed

- `flotila deploy -dir` now also honours a `.flotilaignore` file next to
  `.dockerignore`; files it names are no longer uploaded.
- A new app with an SSH repository does not build on its first save: it
  answers `waiting: deploy_key` until the shown public key is added to the
  repository. Copies and clones of SSH apps get their own key.

### Added

- CLI self-update: `flotila upgrade` (alias `self-update`) installs the
  release the control plane recommends (`cli` in `GET /api/system`),
  `-version` or `-latest`, downloaded from GitHub over HTTPS with the
  tarball's SHA-256 checked against `SHA256SUMS` before the binary is
  replaced; `-check`, never a downgrade without `-force`; a daily notice
  when the CLI is older than the control plane's minor
  (`FLOTILA_NO_UPDATE_CHECK`) (#831).
- Watch mode: `flotila deploy -dir DIR -watch` uploads, builds and
  deploys again after each quiet period of changes (`-debounce`, default
  2 s), on one status line; failures wait for the next change, network
  errors retry; `-once-healthy`; protected environments and image apps
  refused up front (#846).
- Git over SSH: `git@host:org/repo.git` or `ssh://` repositories with a
  per-app ed25519 deploy key (private half only in the build's variable),
  strict host key checking with `source.known_hosts` or a key pinned at
  the first fetch; Deploy key card with rotate/pin and a branch list,
  `flotila apps deploy-key`, Terraform `source.known_hosts` and
  `deploy_key`; Bitbucket push webhooks (#832).

## [0.57.0] - 2026-12-26

Know what changed, see what a delete would break, and keep keys out of
your images.

### Breaking / action needed

- Data version 4 (no data moves): during a rolling upgrade, replicas
  still on an older release turn read-only once one replica runs 0.57.0,
  so upgrade all replicas together as usual.
- Git apps now scan each build for committed secrets in `warn` mode by
  default (nothing is blocked); `secrets_found` is a new notification
  event. Set `source.secret_scan.mode: off` to opt out.

### Added

- Audit change sets: audited writes of apps, databases, projects, env
  groups, alert rules, users, teams, policies and settings records keep
  what changed as flattened paths (`services[web].memory_mb: 256 -> 512`);
  secret values are never stored, not even hashed, only `(set)` or
  `(changed)`; `changes` in `GET /api/events` with `field=`/`name=`
  filters, export and audit streaming; the Events page opens each change,
  the database page shows recent changes, `flotila events -diff`;
  changes outside a project are for cluster admins only (#827).
- Delete impact: `DELETE ...?dry_run=true` on apps, databases,
  environments and projects answers what depends on the target
  (references, `depends_on`, followers, linked apps, shared domains,
  dashboards, checks, status pages, alert rules, pipelines, GitOps), what
  is destroyed and kept, the monthly cost freed and whether the delete
  would be refused; not audited; shown in every delete dialog, `flotila
  env delete` asks first, MCP `delete_impact` (#828).
- Secret scanning of git builds: a build step scans the checkout (all
  files first, then the files changed since the last clean scan) with
  built-in rules for cloud, forge, chat and payment tokens, private keys
  and high-entropy assignments; findings keep only a hash and at most 4
  characters; `source.secret_scan` mode off/warn/block with an ignore list
  of paths and finding hashes, guardrail policy `secret_scan`; findings on
  the Builds tab and the security checklist, `flotila builds findings`,
  Terraform `secret_scan` (#829).

## [0.56.0] - 2026-12-26

Notice trouble before users do: errors grouped from the logs, backups
that look wrong, and domains about to expire.

### Breaking / action needed

- None. Backup jobs registered before this release record their runs
  without sizes until the upgrade re-renders them (Components → Platform
  jobs). Error tracking needs central logs; domain expiry lookups go out
  over HTTPS to the registries' RDAP servers.

### Added

- Error tracking: a loop groups the error lines of each app in central
  logs (multi-line stack traces of Go, Python, Node, Java, Ruby and PHP
  joined) by service, exception type and top frames after normalizing
  numbers, IDs and paths; per group first/last seen, hourly counts over 7
  days, a masked sample and the version it first appeared in; open,
  resolved or ignored; `error_new` for a new group or a regression (not
  for what the first run finds); Errors tab on the app page, `flotila
  errors`, MCP `app_errors` (#824).
- Backup anomalies: each finished database or app backup is recorded with
  its size, added bytes, files and duration (last 60 runs);
  `backup_anomaly` fires when a backup is much smaller (50 %) or slower
  (3×) than the median of the ones before it, or after 3 failures in a
  row; thresholds per project (`backups.anomaly`) and database; restores,
  refreshes and imports start the comparison afresh; Backup history card
  with charts, `GET /api/{dbs,apps}/{id}/backups/stats` (#825).
- Domain registration expiry: the registrable domain of every app domain,
  status page domain, the apps domain and flotila's own domain is looked
  up daily over RDAP (registrar, expiry, status, name servers);
  `domain_expiring` at 30/14/7/1 days (settable) and `domain_status` for
  holds and redemption, sent to the projects using the domain; health
  check `domains`; Domain registrations cards on the Edge page and the
  project's Domains (#826).

### Fixed

- The Pinned backups card no longer resets the project's other backup
  settings when saved.

## [0.55.0] - 2026-12-26

See inside the control plane, hear back when your work is done, and put
a finished project away.

### Breaking / action needed

- None. Control-plane traces start only while the trace collector runs
  (or `FLOTILA_OTEL_ENDPOINT` is set); `FLOTILA_TRACE_SAMPLE` (default
  0.1) sets the share of ordinary requests kept.

### Added

- Traces of the control plane: a trace per API request (route pattern,
  method, status, kind of caller) and per background loop run with child
  spans for Nomad API calls and outbound requests (host only), sent as
  OTLP/HTTP JSON; tail-sampled (errors, 5xx and runs over 1 s always
  kept), a bounded queue that drops on overflow; visible to admins only,
  who get `X-Flotila-Trace` and have their `traceparent` continued; a
  Control plane filter on the Traces page, error messages and toasts link
  the trace (#799).
- Desktop notifications: an opt-in per user (`desktop` in
  `/api/me/prefs`) shows browser notifications while a flotila tab is
  open for builds and deploys the user started (builds record their
  starter), runs from the Runs tab and approvals waiting for them; one
  tab polls for all; "Notify me when done" on the deploy progress (#800).
- Archive a project: `POST /api/projects/{p}/archive` and `.../unarchive`
  (project admin): apps paused and cron suspended, databases stopped
  after a final backup (volumes and backups kept), previews, pipelines,
  schedules, GitOps, rollouts and pushed builds wait, writes answer 423
  `archived`; unarchive starts the databases first, then resumes the apps
  with their counts; lists filter by `?archived`, costs, idle apps,
  digests, budgets and uptime leave it out; Danger zone card and banner,
  `flotila projects archive|unarchive|status`, Terraform `archived`
  (#801).

## [0.54.0] - 2026-12-26

Keep apps current and find your way: update apps deployed from a
template, connect to a database from any client, and get help where you
are.

### Breaking / action needed

- None. Apps deployed from a template before this release get no update
  offers (their origin was not recorded).

### Added

- Template updates: an app deployed from a template records the template,
  its version, the instance name and its non-secret params (secret ones by
  name only) with a hash of every setting; `GET /api/apps/{id}/template-update`
  compares it with the newer template re-expanded with those params
  (image tags, new env keys, resources, services), marks what the user
  changed since (kept unless chosen) and never generates secrets again;
  `POST` applies the chosen changes as one PATCH (approvals, freezes,
  policies; optional pre-change backup of linked databases);
  `template_update_available` once per version; a banner and review
  dialog on the app page, "N apps can update" in the gallery, `flotila
  apps template-update [-apply]` (#796).
- Database Connect dialog: the URL, the client command (psql, mysql,
  mariadb, mongosh, redis-cli, valkey-cli), JDBC, Prisma, SQLAlchemy/
  Django, Node, Go and Rails snippets, with the app's credentials or a
  temporary user made on the spot, from a laptop (`flotila proxy` on a
  fixed port, the pooler too) or inside the cluster; passwords hidden
  until revealed and never stored (#797).
- Contextual help and docs search: "?" links to the matching docs on page
  titles, form sections and key cards from one table checked against the
  docs at build time, rewritten hints for the trickiest fields, and a
  Docs group in the command palette from an index built with the UI
  (#798).

## [0.53.0] - 2026-12-26

Run it in production with fewer surprises: know whether a deploy fits
before it is stuck, tell users about maintenance inside flotila, and see
what changed after an upgrade and when a new release is out.

### Breaking / action needed

- None. The update check asks the GitHub releases API once a day (a plain
  GET, no identifying data); turn it off on the System page or with
  `FLOTILA_UPDATE_CHECK_URL=off`. Saves that do not fit the cluster only
  warn unless a guardrail policy sets `capacity: true`.

### Added

- Capacity check before deploys: app and database saves, plans and dry
  runs check whether the instances fit the free CPU, memory, disk and
  GPUs of their pool's ready nodes (counting the extra instance a rolling
  update starts) and answer a `capacity:` warning; policy `capacity: true`
  refuses saves that ask for more than before; `POST /api/apps/{id}/fit`
  for the form; a Capacity card per pool on the Cluster page with a
  30-day trend and "full in ~N days" (`GET /api/cluster/capacity`), the
  `capacity_low` alert (85 %) and the `capacity` health check; pools an
  autoscaling group can grow say so instead (#793).
- Announcements: cluster admins publish banners (Markdown, info/warning/
  critical, start/end, all users or projects, dismissible, optionally
  public on the sign-in page and sent to channels) at
  `/api/announcements`; node maintenance windows and rolling upgrades can
  announce themselves; the CLI prints new ones on stderr
  (`FLOTILA_NO_ANNOUNCEMENTS=1`), `flotila announcements`;
  `announcement_created` events (#794).
- What's new and an update check: the binary carries the CHANGELOG;
  each user sees the releases since their last seen one once after an
  upgrade (`GET /api/system/whats-new`, `seen_version` in prefs), from
  the palette, System page and sidebar too; a daily check of the GitHub
  releases (`GET/PUT /api/system/update`, `POST .../check`) shows admins
  "vY available" with its Breaking / action needed,
  `flotila_update_available` events, the `version` health check, and the
  new `flotila version [-check] [-json]` (#795).

### Fixed

- `GET /api/alerts` finds built-in rules by name, so a built-in alert kind
  listed after a custom kind no longer panics.

## [0.52.0] - 2026-12-26

Respond to a suspected compromise with one switch, and rotate a secret
without making one up.

### Breaking / action needed

- None. Lockdown is off until an admin turns it on.

### Added

- Lockdown mode: `POST /api/hardening/lockdown {reason, scope}` (cluster
  admin, re-auth) / `DELETE` to lift, cluster-wide or one project; while
  on, non-admins' changes answer 423 `lockdown`, their API and CI tokens
  401 unless in `allow_tokens`; terminals, file copies, proxies and
  temporary database credentials only for admins with a reason; deploy
  hooks, registry webhooks, scheduled deploys and release pipelines
  refused or held, GitOps applies, image-watch rollouts and rollout
  batches paused; pushes, previews and base image rebuilds start no
  build (finished builds deploy after the lift); backups, alerts and
  uptime checks keep running. Optionally ends other sessions and deletes
  non-admin tokens; `lockdown_enabled`/`lockdown_lifted` to every
  channel, the `lockdown` health check, a red banner, a Lockdown card on
  the Users page, `flotila lockdown on|off|status` (#790).
- Rotate generated secrets: `POST /api/apps/{id}/env/rotate` and
  `POST /api/projects/{p}/env-groups/{g}/rotate` (deployer, `env` scope,
  re-auth) give keys new random values of the same length, alphabet and
  prefix (or a `format` such as `hex:64`) as one env change through the
  normal PATCH path (approvals, freezes, policies, audit, `?dry_run`);
  references, external and sealed secrets, keys and certificates refused
  with the reason; history versions marked `rotated`, `secret_rotated`
  events; Rotate in the env card and the stale secrets list, `flotila
  env rotate` (#792).

## [0.51.0] - 2026-12-25

From your laptop to the cluster with less friction: run local code
against the app's databases, understand why a build failed, turn any
form into code, and trim API tokens to what they use.

### Breaking / action needed

- None. The new `POST /api/as-code` changes nothing and works in
  read-only mode.

### Added

- `flotila dev [-a APP] [-role] [-ttl] [-env-file] -- CMD`: runs a local
  command with the app's linked postgres, mysql and mariadb databases
  tunnelled to local ports under temporary credentials (readonly by
  default, access policy reasons and grants as for `db connect`), the
  link variables pointing at them; tunnels closed and credentials revoked
  on exit or a signal; other kinds skipped with the reason; a "Develop
  locally" hint on the app's Databases card (#787).
- Build failure explanations: `GET /api/apps/{id}/builds/{build}/explain`
  classifies a failed build (missing Dockerfile, Railpack detection, git
  clone, missing QEMU platform, build secret, disk full, out of memory,
  registry push, base image pull, dependency install, compile error,
  timeout, repo config, not started, node lost) with a hint, a docs link
  and the matching log lines (masked, `logs` scope); a card above the
  failed build's log, one line in `build_failed` notifications,
  `flotila deploy -wait`, the new `flotila builds [BUILD]` and the MCP
  tool `build_explain` (#788).
- Show as code: `POST /api/as-code` renders a saved app, database or
  project, or the unsaved body of the app, database, project, env group,
  alert rule and uptime check forms, as a `flotila.yaml` fragment (with
  the project's settings so `apply` without `-prune` changes only that
  record), CLI commands, `curl` with `$FLOTILA_TOKEN` and a Terraform
  resource; secret values are never printed (`${NAME}` placeholders,
  `null` = keep, `<set me>`, sensitive variables); "Show as code" in the
  six forms and on the app and database pages (#789).
- API token scope right-sizing: each token's and CI rule's used scopes
  and projects recorded (no paths or bodies) in `flotila/token-usage/`,
  `GET /api/tokens/{id}/usage`, used vs granted on the token lists and
  `suggested_scopes`/`suggested_projects` after 14 days; `PATCH
  .../tokens/{id}` only narrows (audited); "Narrow to used" in the UI,
  `flotila tokens usage|narrow` (#791).

### Changed

- The `flotila-hello` image's OCI title and description are its own
  instead of the repository's (#802).

## [0.50.1] - 2026-12-25

A small follow-up: SCIM can no longer lock everyone out, the demo app is
released as an image, and the compose test corpus is permissively licensed.

### Breaking / action needed

- None. A SCIM `PATCH`/`PUT` that disables, or a `DELETE` that removes,
  the last enabled admin now answers 409 `mutability`; make another user
  an admin first.

### Fixed

- SCIM never disables or deletes the last enabled admin, so an identity
  provider's deprovisioning cannot lock everyone out (#782).

### Added

- The demo app is tested in CI and each release publishes its image as
  `ghcr.io/pipozzz/flotila-hello` (#628).

### Changed

- The compose import test corpus replaces its AGPL/GPL files with MIT,
  Apache-2.0 and MPL-2.0 ones and a few written for the corpus (#780).
- The documentation's home page screenshots are retaken with the current
  UI (#783).

## [0.50.0] - 2026-12-25

Know what to do when something fires and use flotila from any screen:
runbook links on every alert, high-contrast themes with reduced motion,
and the main pages laid out for phones.

### Breaking / action needed

- None. Alert rules without a `runbook` now link to their kind's section
  of the new runbooks guide; set `runbook` on a rule to point at your own
  page or the app's notes. Appearance settings are stored per user in
  `/api/me/prefs` (`appearance`).

### Added

- Runbooks on alerts: an alert rule's `runbook` (an http(s) URL or
  `notes#<heading>` of the firing app or database, default the guide's
  section for the alert) in every notification channel and message
  template, the event log, the inbox, incidents and their acknowledge
  page, the firing list, Diagnose and the database Health card; inbound
  alerts keep `runbook_url`; notes headings get copyable anchors (#757).
- High contrast and reduced motion: Account → Appearance chooses theme,
  contrast and motion (System follows `prefers-contrast` and
  `prefers-reduced-motion`), saved per user; high-contrast light and dark
  themes at 7:1; build and rollout status announced to screen readers;
  the accessibility test runs in both high-contrast themes (#758).
- Narrow screens: the main pages at 360-430 px without sideways scrolling,
  the app list as cards, the open tab kept in view, sticky primary
  actions, 44 px touch targets and full-screen dialogs;
  `test/ui/narrow.mjs` fails on any page wider than the screen (#756).

## [0.49.0] - 2026-12-25

Make the dangerous moves need two people and answer suspicious activity
in one click: a two-person rule for admin actions, responses and address
blocks for findings, and credentials pasted into env values caught on
save.

### Breaking / action needed

- None by default: the two-person rule (`PUT /api/admin-approval`) and
  automatic responses to findings are off until an admin turns them on.
  Saving an app or env group whose env holds something that looks like a
  credential now answers `warnings` naming the key and its kind (never the
  value), and masking treats such keys as secrets; `not_secret_keys`
  overrides the detection and the project's secret patterns.

### Added

- Two-person rule: with `flotila/admin-approval` on, chosen admin actions
  (users, projects, purges, security policies, hardening, backups; admin
  accounts always) are held in `need()`, stored with the body sealed to
  the cluster's key and answered 202; another admin approves and the
  request is replayed as them with their roles and scopes, the response
  going to the approver; needs two enabled admins, suspended when fewer
  remain, the root token is break glass and recorded as
  `admin_approval_bypassed`; Two-person rule card on the Users page (#754).
- Responses to suspicious activity: findings name their user, token and
  addresses; `POST /api/security/anomalies/{id}/respond` ends sessions,
  disables the user, revokes the token or blocks an address, with undo
  for the user and the block and refusals that keep you and the last admin
  in; address blocks (`GET/POST/DELETE /api/security/blocks`, 403
  `address_blocked`, never private ranges, trusted proxies or the root
  token); opt-in automatic responses per detector (#755).
- Credentials in env values: GitHub/GitLab/Slack/Stripe/AWS/Google/
  OpenAI/Anthropic/npm/SendGrid keys, JWTs and private keys detected on
  save, in the .env import preview and the CLI, treated as secrets by
  masking and stale secret reminders; an app's `secret_keys` /
  `not_secret_keys` (export, Terraform), a security checklist item and
  hints in the app form (#753).

## [0.48.0] - 2026-12-25

Get an app running from a repository link and keep it current: a deploy
button for READMEs, list views to sort and group a large environment, and
git apps rebuilt when their base image moves.

### Breaking / action needed

- None. `source.base_updates` is `off` until an app turns it on; `GET
  /api/apps` gains a `deployed_at` field. The digests of base images come
  from BuildKit's progress lines or a registry lookup; a build that prints
  neither records the tag without a digest.

### Added

- Deploy button: `GET /api/detect?repo=&ref=&path=` (deployer) reads a
  repository through a GitHub/GitLab/Gitea connection or anonymously for
  public repositories and runs `flotila init`'s detection (now shared in
  `internal/detect`); `#/new?repo=` creates the project, database and app
  in one click, a `flotila.yaml` goes through plan/apply; a README badge
  and a page on flotila.dev that opens your own cluster (#750).
- App list views: columns (status, instances, domains, labels, image,
  CPU, memory, cost, last deploy), sorting, grouping by status,
  environment or label, the whole project at once and a filter, kept in
  the URL; saved views per user in `GET/PUT /api/me/prefs` (#752).
- Base image updates: a git source's `base_updates` `notify` or `rebuild`
  records the images its Dockerfile or Railpack plan builds from, checks
  their tags every 6 hours once per image, raises `base_image_updated` and
  can rebuild at most once a day through approvals, freezes and policies;
  `GET /api/apps/{id}/base-images`, a Base images card on the Builds tab,
  Terraform `source.base_updates` (#751).

## [0.47.0] - 2026-12-25

Know who touched production and how an image was made: shells, file
copies and proxies in protected environments can ask why and wait for an
approval, jobs changed outside flotila are caught, and every build
carries signed SLSA provenance.

### Breaking / action needed

- None for existing setups: the new terminal settings
  (`terminal.require_reason`, `terminal.require_approval`) and
  `signatures.require_provenance` are off until a project turns them on.
  Job drift detection starts by taking the jobs as they are; changes made
  with the Nomad CLI afterwards raise `job_drift`.

### Added

- Session reasons and approvals: with `terminal.require_reason` a shell,
  file copy, proxy tunnel or SQL console write needs a reason (header
  `X-Flotila-Reason`/`-Base64` or the websocket subprotocol
  `reason.<base64url>`), kept in the recording, the event and the audit
  note (428 `reason_required`); with `terminal.require_approval` a session
  in a protected environment needs a grant of 15 minutes to 4 hours from
  an approver, built on access requests (kind `session`, inbox,
  notifications, break glass); `GET /api/{apps,dbs}/{id}/session-access`,
  `-reason`, `-minutes`, `-no-wait` on `exec`, `cp`, `proxy` and
  `db query -write` (#747).
- Job drift: each job flotila registers is read back and hashed (counts
  and Nomad's own fields left out) in `flotila/job-specs/`; a loop raises
  `job_drift` with Nomad's diff and the token accessor for a job changed
  outside flotila, autoscaling and auto-revert excepted;
  `GET /api/job-drift`, restore through the save path or accept, a health
  check and a Security page card (#748).
- SLSA provenance: every git build gets an in-toto SLSA v1 statement
  (repository, ref, commit, builder, the sha256 of its Dockerfile or
  Railpack plan, build argument and secret names, platforms, times)
  attached as a cosign attestation and signed with the project's key when
  it signs builds; `signatures.require_provenance` checks it on deploy;
  `GET /api/apps/{id}/builds/{build}/provenance`, a Provenance dialog on
  the Builds tab and a Security checklist item (#749).

## [0.46.0] - 2026-12-25

See before you save and find things faster: a review of what a save will
do, pinned items that follow you across browsers, and log lines that read
like structured data.

### Breaking / action needed

- Security fix: a write request with `?dry_run=true` skipped the
  read-only guard and the audit log on every route, even routes that do
  not support a dry run, where the action still happened (for example
  `DELETE /api/apps/{id}?dry_run=true` deleted the app without an audit
  entry). Only routes that honour the flag (app PUT/PATCH, autoscaling
  and watch checks) treat it as a dry run now.
- The app form's save button is now "Review and deploy" and opens a
  review dialog first.

### Added

- Review changes before saving: `PUT/PATCH /api/apps/{id}?dry_run=true`
  runs every check of a save (validation, policies, quotas, freezes,
  approvals, domains, signatures) and answers the settings diff, env keys
  added/changed/removed (never values) and a Nomad plan per service
  (restart, in place, start, nothing), storing nothing; a Review dialog
  in the app form, `flotila env set|unset -dry-run` (#744).
- Pinned items: apps, databases, projects, environments, dashboards and
  saved log searches pinned per user in `flotila/user-prefs/<user>`
  (`GET/PUT /api/me/prefs`), shown at the top of the sidebar and the
  command palette with recent items (#745).
- Structured log viewer: JSON and logfmt lines parsed in the browser into
  time, level, message and fields, levels guessed for plain text with
  stack traces kept together, wrap and relative times, the lines around a
  line in central log search (`after=` on `GET /api/logs`) and links to a
  line or a time range (#746).

## [0.45.0] - 2026-12-25

See what happened and notice what should not have: one activity timeline
per app, alerts on suspicious activity in the audit log, and forms that
keep a draft so a half-filled form is never lost.

### Breaking / action needed

- Audit details carry more: sign-ins end with ` from <ip>`, user and team
  changes say what changed (`role viewer -> admin`, `bindings changed`,
  `members changed`), and revealing database credentials is an audit
  event with method `READ`. Tools that parse audit text may need a look.
- API tokens record the address they were created from and the networks
  they were used from; a fresh token used from another network raises
  `token_new_address`.
- `suspicious_activity` is on by default for notification channels and
  always in admins' inbox; turn detectors off or tune them in
  `PUT /api/security/anomalies/policy` or the Security page.

### Added

- App activity timeline: `GET /api/apps/{id}/activity` merges deploy
  records (classified like the chart markers, with the settings that
  changed), env history (key names only), incidents and the event log
  (builds, approvals, alerts, cron failures, restarts, notes) with a
  cursor and kind filters; an Activity tab grouped by day,
  `flotila activity`, `flotila open -activity`, MCP `app_activity`
  (#731).
- Suspicious activity alerts: a loop over new events with detectors for
  mass deletes, mass secret reads, a fresh token from another network,
  root token use without break glass, role escalation, sign-ins from many
  networks and rate-limit storms; findings with the events behind them in
  `GET /api/security/anomalies`, acknowledge, a Security page card and a
  Detectors dialog (#732).
- Form drafts: the app, database, rollout, watch, check, template deploy
  and preview forms keep a draft in the browser (never secret values) for
  7 days, offered on return with Restore/Discard and a warning when the
  record changed since; leaving a form with unsaved changes asks first
  (#733).

## [0.44.0] - 2026-12-25

Fewer ways to lose work or leave doors open: undo an app's last change,
see and copy one app's variables across environments, and let unused
accounts and tokens expire on their own.

### Breaking / action needed

- `PUT`, `PATCH`, pause and resume of an app now answer `etag` in the
  body too (additive).
- A new `dormancy` health check warns about accounts and API tokens
  unused for 90 days or more while no dormancy policy is set: set one on
  the Users page, or accept the warning.

### Added

- Undo the last change of an app: `GET/POST /api/apps/{id}/undo` brings
  back what the newest deploy replaced through the normal gated PATCH as
  the caller (approvals, freezes, policies), check-and-set so a change by
  someone else is never overwritten (412), env values and config files
  restored from history by hash; a toast with Undo after saves, "Undo
  last change" in the app's menu, `flotila undo`, MCP `undo_app` (#728).
- Dormant accounts and unused tokens: a policy (`users_days`,
  `tokens_days`, `warn_days`, exemptions, SSO/SCIM accounts opt-in) in
  `GET/PUT /api/dormancy/policy` with a preview; an hourly loop warns the
  owner first (`account_dormant`, `token_dormant`) and acts no sooner
  than `warn_days` later; never the last enabled admin or the root token;
  the last successful sign-in kept beyond the 90-day history (#729).
- Env matrix: one app's env keys against the project's environments in
  `GET /api/projects/{p}/env-matrix?app=NAME` (set, missing, equal values
  by letter, group and link keys; never values or hashes), copying a
  value server-side with `POST .../env-matrix/copy` through each app's
  gated PATCH (copying out of a protected environment needs the
  project's admin); a card in project settings, `flotila env matrix`
  (#730).

## [0.43.0] - 2026-12-25

Know what needs you and what is wrong: an inbox of what concerns you in
the UI, a one-page diagnosis of an app, and secret values masked
wherever flotila shows an app's output.

### Breaking / action needed

- Values of secret env keys (the project's stale-secret patterns or the
  defaults `*_KEY`, `*_SECRET`, `*_TOKEN`, `*PASSWORD*`, build secrets,
  linked database passwords and URLs with a password) now show as
  `••••<KEY>` in app, run, release, build and cron output, central log
  search and tail, deploy failure explanations and terminal playback.
  Scripts that read a secret back from logs through the API see the
  masked form; a project's admin can turn it off with
  `logs.mask_secrets: false` (Logs page, log exclusions API). The stored
  logs and log drains are unchanged.

### Added

- In-app inbox: a bell with an unread count and a panel of what concerns
  you (approvals and access requests you may decide, incidents that paged
  you, the events of your personal notification subscriptions or by
  default your own deploys, and your account's tokens, invites and
  sign-ins), `#/inbox`, `GET /api/me/inbox`, `POST /api/me/inbox/read`;
  events record the user they concern (#722).
- Secret masking in output with an Aho-Corasick matcher per app (also
  URL-encoded and base64 forms), a `secret_in_logs` finding once per
  app, key and day, and a "Output prints no secrets" check on the
  Security tab; a log search no longer matches inside a masked value
  (#723).
- Diagnose an app: `GET /api/apps/{id}/diagnose` runs 15 checks
  (state, instances, last deploy, health checks, memory and CPU, edge,
  traffic and SLOs, databases, env references, volumes, alerts, image
  policy, freezes and approvals, error logs) with a finding, why it
  matters and what to do; a Diagnose tab, a banner on degraded apps,
  `flotila doctor -a APP`, MCP `diagnose_app`, a troubleshooting guide
  (#724).

## [0.42.0] - 2026-12-25

Security and usability: sensitive actions ask a browser session to
confirm who it is, new passwords must not be common or breached, an
access review shows who can touch a project, the app page shows a deploy
as it happens, and the database page opens with a summary.

### Breaking / action needed

- Sensitive actions from the browser (API tokens, passwords, 2FA and
  passkeys, sign-in policies, users and teams, invites, SSO and SCIM,
  deleting projects and environments, purging apps and databases,
  database credentials, the backup repository) need a sign-in or a
  confirmation within the last 10 minutes; otherwise they answer 403
  `reauth_required` and the UI asks for the password (and code), a
  passkey or SSO. API tokens, CI tokens and deploy hooks are not
  affected. `reauth_minutes` in the session policy changes the window (0
  turns it off).
- New passwords are checked: shorter than the minimum, a common password
  (also with leetspeak or a few digits added), a sequence or repeat, or
  mostly the user name are refused with 422. Existing passwords keep
  working; accounts signing in with a weak one see a banner asking to
  change it.

### Added

- Step-up re-authentication for sensitive actions: `POST /api/me/reauth`
  (password + code, or a passkey), SSO with `prompt=login`/`ForceAuthn`,
  confirmations in the sign-in history, a dialog in the UI that retries
  the request (#704).
- Password policy: an embedded list of common passwords (SecLists, MIT,
  stored as hashes), checks for sequences and the user name, a minimum
  length of 10-64 and an optional Have I Been Pwned range check (off by
  default, only a 5-character hash prefix leaves) in
  `GET/PUT /api/password-policy`; a strength meter on every password
  field and a weak-password chip on the Users page (#712).
- Access review per project: `GET /api/projects/{p}/access-review` lists
  users, teams, tokens, CI trust rules, deploy hooks, invites and
  just-in-time elevations with how they get in and flags (unused for 90
  days, never expires, no 2FA, broad, admin), revocation in bulk, a CSV
  export, "mark as reviewed" attestations and an optional reminder
  (`access_review_due`, digest line); `flotila access review` (#711).
- Deploy progress on the app page: build, approval or freeze, release
  command, rollout, verification and the explanation of a failure with
  retry and rollback actions, from `GET /api/apps/{id}/progress`, live
  while a deploy runs; `flotila deploy -wait` prints the same steps
  (#710).
- Database page summary: how to connect, the apps using it, backups
  (newest run, next run, retention), size and growth, version and
  updates, health; backups read from the new
  `GET /api/dbs/{id}/backups/status`, which never starts restic (#708).

## [0.41.0] - 2026-12-25

Usability of the compose and `docker run` imports: the gaps the
real-world corpus showed in 0.40 are closed, so more files convert into
something that runs as is. The control plane's UI gets browser security
headers and a strict Content-Security-Policy, and a round of polish.

### Breaking / action needed

- `flotila import compose` and `flotila import docker-run` convert some
  files differently, so review a re-run import's flotila.yaml before
  applying it:
  - published UDP ports become extra ports (or the service's own port)
    with `udp_port: auto`, and a port open for TCP and UDP is no longer
    taken as the HTTP port;
  - a service without ports that others reach by URL gets that port with
    a TCP check;
  - a user variable naming a role the database's init script makes
    becomes the link's user;
  - `minio1`..`minioN` become one s3 service named after the prefix;
  - Immich's VectorChord postgres becomes postgres with pgvector, and
    Supabase's postgres stays an app with its own image.
- The control plane now sends browser security headers on every response,
  and the UI runs under a strict Content-Security-Policy: it can no longer
  be framed by another site, and inline scripts are refused. A reverse
  proxy in front of flotila that adds its own CSP or frame headers should
  not loosen them; the status page widget (`/embed`) keeps its own
  `embed_origins` rule.

### Added

- Browser security headers on every control plane response
  (`X-Frame-Options: DENY`, `frame-ancestors 'none'`, `nosniff`,
  `Referrer-Policy`, `Cross-Origin-Opener-Policy`, `Permissions-Policy`,
  HSTS over https) and a strict CSP for the UI (`script-src 'self'`); the
  UI tests fail on any CSP violation (#703).

- Compose import: published UDP ports become extra ports with
  `udp_port: auto`, and a UDP-only service (DNS, a game server) takes its
  first UDP port as its own; `443/udp` (HTTP/3) is left to the edge. The
  same applies to `docker run -p …/udp` (#697).
- Compose import: a service without `ports`/`expose` that others reach by
  `http://<service>:<port>` gets that port with a TCP check and no domain,
  so the references become service addresses and `depends_on` on it is
  kept (Baserow, Penpot, Supabase, Zammad) (#696).
- Compose import: a distributed MinIO is one s3 service; `*_SEEDS` hosts
  are linked; connection URLs and user variables with a role of their own
  are reported, with the fix (a link `role` or a database user) (#699).
- Compose import: Immich's postgres becomes postgres with pgvector and
  `DB_VECTOR_EXTENSION=pgvector` on the apps that link it; Supabase's
  postgres stays an app with its image and volume on port 5432 (#698).

### Fixed

- UI polish: the Overview's headline counts what its list shows (now
  "Fleet status", grouped into needs attention, in progress and asleep or
  stopped), its bars are coloured by state, counts read "1 app · 3
  databases" everywhere, environment names get the room on project cards,
  byte charts no longer cut their axis labels (one cause behind a memory
  chart that looked wrong), and the environment map fits a phone screen
  (#709).

## [0.40.0] - 2026-12-25

Quality and operations: the compose import is tested against 40 real
compose files of popular projects (and fixed where they showed problems),
and a service can run one instance on every node.

### Breaking / action needed

- `flotila import compose` converts some files differently, so review a
  re-run import's flotila.yaml before applying it:
  - pgvector, PostGIS and TimescaleDB images become postgres databases
    with that extension (they used to be refused);
  - placeholder database URLs are linked;
  - database names are no longer guessed from values like `off` or `true`;
  - host files such as `/etc/localtime` are dropped instead of becoming
    empty volumes;
  - `deploy.mode: global` becomes a global service.
- The Kubernetes import turns a DaemonSet into a global service.

### Added

- Global services: a service's `mode: global` runs one instance on every
  ready node of its pool, as a Nomad system job (an app's services are all
  global or all replicated). Count, autoscaling, canary and blue-green,
  sleeping, schedules and volumes are refused with it, and pausing stops
  it on every node. Quotas, usage and costs count one instance per node.
  Available as "Run on every node" in the service form, compose
  `deploy.mode: global`, Kubernetes DaemonSets and Terraform
  `services.mode` (#692).
- A real-world compose corpus: 40 compose files and 6 `docker run` lines
  from popular projects, with sources and licences in a README. Each is
  converted, validated like a PUT and compared with a golden output (#691).

### Fixed

- Compose import:
  - a database whose link variable collides with one the app sets gets
    another name;
  - placeholder hosts in database URLs and `REDIS_URL: ${REDIS_URL}` are
    linked;
  - volume targets with a trailing slash are kept;
  - `${VAR}` volume sources become empty volumes instead of being filled
    from the image;
  - another project's database image gets a clear warning;
  - `REDIS_AUTH` is read as a password (#691).
- The `docker run` import ignores `#optional` markers copied from READMEs
  (#691).

## [0.39.0] - 2026-12-25

Easy start from what you already have: a `docker run` line from a README or
the manifests of a Kubernetes app become a flotila.yaml.

### Breaking / action needed

- None.

### Added

- Import from a `docker run` command. The line is read like a shell does,
  turned into a one-service compose document and converted by the compose
  import's rules. Ports, env and `--env-file`, volumes and `--mount`, user,
  resources, health checks and container options (hardening included) are
  mapped. Host-level options are dropped with warnings. Available as
  `POST /api/import/docker-run`, `flotila import docker-run` and the
  import page's docker run tab (#682).
- Import from Kubernetes manifests: Deployments and StatefulSets, Services,
  Ingresses (domains, paths), ConfigMaps and Secrets (env and config
  files), PVCs, CronJobs (cron entries), migration Jobs (the release
  command), init and sidecar containers, probes (health checks), resources
  and securityContext hardening. Database images become linked databases
  and `*.svc.cluster.local` addresses become links; what does not convert
  is listed as a warning. Helm charts are imported from `helm template`
  output. Available as `POST /api/import/kubernetes`, `flotila import
  kubernetes` and a Kubernetes tab (#683).

## [0.38.0] - 2026-12-25

Security by design: services can run with a read-only root filesystem, no
capabilities and no privilege escalation; admins can require that through
guardrail policies, and every app shows how hardened it is.

### Breaking / action needed

- New services get `container.no_new_privileges: true` unless the save sets
  it to `false`. Existing services keep what they had (nothing is
  redeployed by the upgrade). An image that needs setuid binaries (`sudo`,
  `su`, `ping` on some bases) in a new service needs
  `no_new_privileges: false`.
- `flotila import compose` now converts `read_only`, `cap_drop` and
  `security_opt: no-new-privileges` where it used to drop them.

### Added

- A service's and sidecar's `container.read_only` (read-only root
  filesystem, an automatic 64 MB tmpfs at `/tmp` unless one is set),
  `cap_drop` (`ALL` or Docker's default capabilities; adding capabilities
  stays impossible) and `no_new_privileges`. They appear in the form's
  Hardening section, as chips, in Terraform and in compose (#676).
- Guardrail policies' `container` rules `non_root`, `read_only`,
  `no_new_privileges` and `cap_drop_all`, as deny or warn, for every
  service and sidecar. `non_root` passes with `container.user` or reads the
  image's user from its registry. An unreadable image only warns. They
  appear in the policy form and in Terraform `policies.container` (#677).
- A security checklist per app: `GET /api/apps/{id}/security` gives a
  score and grade covering non-root, read-only root, no-new-privileges,
  capabilities, secrets in plain config files, HTTPS headers, a pinned or
  signed image and scan findings. One-click fixes are sent as ordinary
  PATCHes. `GET /api/projects/{p}/security` ranks a project's apps. The
  checklist is on the Security tab, with a Security score card in project
  settings, `flotila security [-fix]` and the MCP tool `app_security`
  (#678).
- Image inspection: the app form reads an image's config from its registry
  and offers to apply its port, volumes (filled from the image) and health
  check path. Available as `GET /api/images/inspect`, `flotila image
  inspect` and the MCP tool `inspect_image` (#681).

## [0.37.0] - 2026-12-24

Volumes and one-shot tasks work the way Docker users expect: an empty
volume starts with what the image has at its path, services of one app can
share a volume, and setup steps run as init tasks in the app's own image.

### Breaking / action needed

- None. `flotila import compose` changes what it makes from some files, so
  review a re-run import's flotila.yaml before applying it:
  - named volumes get `seed: true`, except `nocopy` ones;
  - a named volume that several services of one app use is shared
    (`from`) instead of copied;
  - a service others wait for with `service_completed_successfully`
    becomes an init task of each service that waits for it;
  - a `restart: "no"` service that looks like a migration becomes the
    app's release command.
- `flotila-seed` is now a reserved task name for sidecars.

### Added

- A volume's `seed`: when the volume is empty as an instance starts, a
  prestart task `flotila-seed` in the app's image copies what the image has
  at the volume's path into it, like a Docker named volume. The image
  needs `sh` and `cp`. Available as a form checkbox and Terraform
  `volumes.seed` (#673).
- Shared volumes: a service's volume with `from: <service>` mounts that
  service's volume of the same name at its own path. Both groups claim the
  one host volume in `single-node-multi-writer` mode and run on its node.
  Available in the form's volume rows and Terraform `volumes.from` (#672).
- Sidecar, init and post_stop tasks without an `image` run the app's image
  (the verified digest when signatures pin it), pulled with the app's
  registry credentials. `inherit_env` defaults to true for them. Use them
  for migrations or setup that each instance needs before it starts (#674).

## [0.36.0] - 2026-12-24

Images run the way their compose files expect: a service can replace the
image's entrypoint, set the usual Docker container options, and the
compose import keeps configs, secrets and env files instead of dropping
them.

### Breaking / action needed

- None. `flotila import compose` now converts `entrypoint`, `user`,
  `working_dir`, `init`, `hostname`, `shm_size`, `tmpfs`, `ulimits`,
  `extra_hosts`, `configs`, `secrets` and `env_file` where it used to drop
  them with a warning: review a re-run import's flotila.yaml before
  applying it.

### Added

- A service's, sidecar's and cron entry's `entrypoint` replaces the image's
  ENTRYPOINT (Docker then drops the image's CMD, so `command` is all its
  arguments); the release command, one-off runs and cron entries without
  their own take the first service's. Compose `entrypoint` mapped (an
  empty one makes the command's first word the entrypoint); Entrypoint
  fields in the app form; Terraform `services.entrypoint` (#665).
- A service's and sidecar's `container` block: `user` (never root),
  `working_dir`, `init`, `hostname`, `shm_size_mb`, up to 4 `tmpfs`
  mounts, `ulimits` (`nofile`, `nproc`, `memlock`, `core`) and up to 20
  `extra_hosts` (IP addresses, no loopback, link-local or metadata).
  Privileged mode, capabilities, devices, sysctls and security options stay
  refused. Compose mapped; Container options in the service form;
  Terraform `services.container` (#666).
- The compose import converts top-level `configs` and `secrets` (inline
  `content`, `environment` or `file:`) into the service's config files
  (`secret: true` for secrets) and merges `env_file` under `environment`.
  `flotila import compose` reads the referenced files next to the compose
  file (no paths outside it, 64 KiB each); `POST /api/import/compose`
  takes `{compose, files}` and lists the files it needs; the import page
  uploads them (#667).

## [0.35.0] - 2026-12-24

More apps fit: a service can listen on more than one port, templates can
ask for an edge port without knowing a free one, and ClickHouse speaks
its native protocol to linked apps.

### Breaking / action needed

- ClickHouse services created before this release get the native
  protocol's port on their next save (an edit or any `PATCH`); until then
  linked apps have no `CLICKHOUSE_NATIVE_URL`.

### Added

- A service's `extra_ports` (`[{name, port, tcp_port?, udp_port?}]`, up to
  10): each its own Consul service `<app>-<svc>--<name>`, reached by
  `${{app.svc--name.HOSTPORT}}` (and `HOST`, `PORT`, `INTERNAL_URL`),
  optionally published at the edge as TCP or UDP; no domain or health
  check of its own. Compose import maps a service's other published ports
  to them; the references picker lists them; Extra ports in the service
  form; Terraform `services.extra_ports` (#659).
- `tcp_port: auto` / `udp_port: auto` for a service's and an extra port's
  edge ports: the save keeps the port the setting had or picks the lowest
  free one of 10000-10999, so templates deploy more than once; apps saved
  as templates keep their edge ports as `auto` (#659).
- ClickHouse's native TCP protocol: the Consul service `<id>--native`,
  links' `CLICKHOUSE_NATIVE_URL` (`clickhouse://`), `env_parts`
  `native_hostport`/`native_url`, references `${{db.NATIVE_URL}}` and
  `NATIVE_HOSTPORT`, `native_url` in the credentials and
  `flotila proxy -native` (#658).

## [0.34.0] - 2026-12-24

Apps that work together, made easier: a service can wait for another
app's service before it starts, references are picked from a list
instead of typed from memory, and templates can offer optional parts
(Immich's machine learning is the first).

### Breaking / action needed

- None. The CrowdSec agent job is re-registered once after the upgrade
  (platform jobs re-rendered) to get its new wait for the Local API.

### Added

- A service's `depends_on` may name a service of another app in the same
  environment (`{app, service}`, or `"api.web"`; without a service the
  app's first one with a port): the start waits until it is healthy in
  Consul. Missing apps, services without a port and cycles across apps
  are refused at save. An app whose env or files reference another app's
  address waits for it while that app is still starting. Apply saves
  apps after the ones they wait for; compose `depends_on` on a service
  that became another app maps to it; explain names the apps to check;
  the service form's "Start after" offers "Another app's service…";
  Terraform `services.depends_on.app` (#649).
- Insert reference: next to env values (app form, a service's env, the
  Settings tab's inline edit, env groups) and config file contents, a
  searchable list of what the environment offers (apps' env keys,
  `URL`/`DOMAIN`, service addresses, databases' parts, secret stores)
  inserts the reference at the cursor; references typed by hand that
  would not resolve are flagged with the save's message. The list is
  `GET /api/projects/{p}/references?environment=` (viewer, names only)
  (#648).
- Templates: a param's `options` (a select in the UI, the value checked),
  `when: "${param}"` on apps and databases, and `{when, value, else}` env
  values. The Immich template's `machine_learning` param adds the
  `immich-machine-learning` app `<name>-ml` and points the server at it
  through a service address (#651).
- flotila.dev's home page opens with a short demo: from a folder to an
  app on https in three commands, and what Easy, Powerful and Secure by
  design mean here.

### Fixed

- The CrowdSec agent waits for the Local API (a prestart task over its
  Consul service, and a start that waits for the address) instead of
  failing its first start on a fresh install (#650).

## [0.33.0] - 2026-12-24

Apps reach each other inside the cluster: `${{api.HOSTPORT}}` and friends
give an app another app's service address, rendered on the node from
Consul, also inside a longer value and in config files. Plus fixes found
by upgrading a running v0.31 cluster to v0.32's nodes without bind mounts.

### Breaking / action needed

- Coming from v0.31 or older and not yet upgraded: run bootstrap.sh
  again on every node as v0.32.0 says. This release finishes that
  switch-over without manual steps: the CrowdSec jobs are re-rendered,
  and a node's leftover log collector or CrowdSec agent of the old mode
  is stopped once the new one runs there (#639).
- Compose imports now map a URL of another service (`http://api:3000/v1`)
  to its service address (`http://${{api.web.HOSTPORT}}/v1`) instead of
  its public domain; the Render import maps `fromService` `host`/`port`/
  `hostport` the same way (#634).

### Added

- Service addresses in env references: `${{api.HOSTPORT}}`, `HOST`,
  `PORT` and `INTERNAL_URL` (`http://host:port`) of an app's first service
  with a port, or `${{api.worker.HOSTPORT}}` of a named one. Rendered on
  the node from the Consul catalog (the first healthy instance; a move
  restarts the referencing tasks, spread over 30 s), they may sit inside a
  longer value (`http://${{api.HOSTPORT}}/v1`, up to 4) and in config
  files (an nginx `upstream`); the text around them stays in the service's
  own variable, the job names only the service. An app's own env key of
  the same name still wins for `${{api.KEY}}` (#634).
- A check that every built-in template's images still resolve in their
  registries (`go test -tags network -run TestTemplateImages
  ./internal/templates/`) (#640).
- `test/bootstrap/upgrade-binds.sh` upgrades a running v0.31.0 cluster
  node by node and checks apps, backups, restores, logs and CrowdSec
  (#639).

### Fixed

- CrowdSec's jobs are platform jobs of the re-render after an upgrade, so
  their agents get the Docker socket volume group (#639).
- A node set up again by bootstrap.sh no longer keeps the log collector
  or CrowdSec agent of its old mode next to the new one (every log line
  was stored twice) (#639).
- The first volume backup after a node's re-run waits for its volume alias
  (up to 30 s) instead of keeping a bind mount for 30 minutes (#639).
- `test/bootstrap/crowdsec.sh` scans only once the agent reads the edge's
  log (#637).
- `flotila apply`, GitOps and template deploys save an app after the apps
  its env references (`${{api.…}}`, also in config files) and its
  `source.from_app` source name, so one plan can create apps that refer to
  each other one way; before, apps were saved alphabetically and a
  reference to an app later in the plan failed with `no app or database`
  (#645).

## [0.32.0] - 2026-12-24

Closing two paths from the control plane to the whole cluster: nodes no
longer let jobs bind-mount host paths (flotila's own jobs reach volumes
and the Docker socket through Nomad host volumes, without stopping
anything), and Raft snapshots are encrypted to a key the operator keeps
outside the cluster. Both need bootstrap.sh run again.

### Breaking / action needed

- **Run bootstrap.sh again on every node** (same flags). It turns off bind
  mounts of host paths in Nomad's Docker plugin (#589): a token that may
  register jobs can no longer mount the node's files. Until a node runs the
  new bootstrap.sh, flotila's jobs keep using bind mounts there; the health
  check **Bind mounts of host paths** lists such nodes.
- Apps with the old backup kind `volume` (a host path) need
  `--host-binds` on the node with the path, or a move to kind `volumes`.
- Raft snapshots are now encrypted to an operator key (#590). Run
  `bootstrap.sh` of this release again on the first node: it makes a key
  pair, prints the private key once and writes it to
  `/etc/flotila/snapshot-key-<time>.txt`. **Copy it outside the cluster
  and delete the file**: a restore needs it
  (`--restore latest --snapshot-key FILE`). Until the re-run, snapshots
  stay unencrypted and the health check `snapshots` warns. Snapshots taken
  before restore without a key.

### Added

- Volume backups, restores and volume usage reach the services' volumes
  through aliases (the `flotila-alias` host volume plugin bootstrap.sh
  installs) instead of bind mounts, without stopping the services; the log
  collector and CrowdSec agents get the Docker socket from the host volume
  `flotila-docker`. Health check `host_binds` (#589).
- Raft snapshots encrypted with age (X25519) before restic stores them,
  so the backup repository's password, which the control plane holds,
  no longer opens Nomad's ACL tokens (#590). The public key lives in the
  snapshot job in `flotila-ops`, which the control plane cannot change;
  `bootstrap.sh --snapshot-recipient age1…` brings your own key, `new`
  rotates it; `--restore` decrypts with `--snapshot-key FILE` and detects
  older plain snapshots; `install.sh` takes `SNAPSHOT_RECIPIENT`. The
  Components page and the System page's backup repository card show
  whether snapshots are encrypted, the health check `snapshots` warns
  when not; `flotila snapshot keygen|encrypt|decrypt|check` work on the
  standard age format.

## [0.31.0] - 2026-12-23

A demo app to show what flotila does: *flotila hello*, a guestbook with
Postgres, a Redis queue and an autoscaled worker, deployed from the
built-in template `hello` and walked through in a 15-minute tour (canary,
rollback, logs and traces, alerts, an SLO, cron and backups). Also a fix
for apps deployed together with a new database.

### Added

- A demo app, flotila hello (`examples/hello`): a guestbook with Postgres,
  a Redis queue and a worker. It shows which instance and version answered
  in a colour per version, and has buttons that slow it down or fail half
  its requests. The built-in template `hello` builds it from flotila's
  repository, with a worker autoscaled on the queue, a release command,
  cron, metrics, traces, an SLO and canary deploys. The Overview and Setup
  offer *Try the demo app* (#624, #625).
- Docs: [A 15-minute tour](https://flotila.dev/guide/tour) deploys the
  demo and walks through a canary, a rollback, logs and traces,
  autoscaling, alerts, an SLO, cron and backups (#626).

### Fixed

- An app deployed together with a new database (a template, or a database
  created a moment before) could start before the database registered and
  run without the link's variables (empty host and URL). A deploy now waits
  for a linked database that is still starting, like `depends_on` (#622).

## [0.30.0] - 2026-12-23

Intuitive, simple, powerful: a new cluster goes from the admin account to
a running app with an address in a few minutes, apps get a name under the
cluster's apps domain without DNS work, databases are created and linked
from the app form, and the app, environment and project pages are
shorter, with one primary action per header, a context-aware command
palette and keyboard shortcuts. The CLI signs in through the browser and
remembers a directory's app.

### Breaking / action needed

- Setup and the Overview checklist changed: after the admin account the
  main step is **Deploy your first app**; backups, notifications, the build
  registry and a new **Apps domain** step follow as "Make it
  production-ready"; skip the apps domain step if you do not want one.
  `GET /api/setup` reports `first_app` instead of `project` (PATCH still
  takes `project`).
- Optional: set an apps domain (Edge page, or re-run `bootstrap.sh` with
  `--apps-domain apps.example.com`) and create the DNS record
  `*.apps.example.com` pointing at the edge.
- Bookmarks of project settings still work (they open General); cards now
  live in sections at `#/p/<project>/settings/<section>`.

### Added

- First run: after the admin account, Setup's main step is **Deploy your first app** (a template or an image, into a new project, with an address under the apps domain, which can be set in place); backups, notifications, the build registry and the apps domain follow as "Make it production-ready", also the Overview checklist's title once the app runs. The app form (and Setup's registry step) installs a missing build registry in place, with progress. `GET /api/setup` has the step `first_app` (done when an app exists) instead of `project` and a `group` per step; PATCH still accepts `project` (#605).
- Apps domain (#602): set a cluster-wide domain such as
  `apps.example.com` (Edge page, Setup, `bootstrap.sh --apps-domain`,
  `PUT /api/cluster/apps-domain`) and create one DNS record
  `*.apps.example.com`; every web app without a domain then gets
  `<name>-<env>-<project>.apps.example.com` with a certificate and no DNS
  work. The app form, template deploys and `flotila init` fill it in,
  `"domains": ["auto"]` asks for it in the API and `flotila.yaml`, the
  names need no TXT claim and belong to the first app, and a DNS check
  (card, Setup, health check `apps_domain`) says whether the wildcard
  reaches the edge; edge DNS can keep the record. The Setup checklist
  has a sixth step, Apps domain (skip it if you do not want one).
- Create and link databases without leaving the page: "New database" in the app form (created on save before the app), "Link to apps" in the database form and "Link an app" on the database page (#603).
- App page: the Overview starts with a summary (domains, instances per
  service, the last deploy, linked databases, env keys) and the services;
  performance, SLOs, history, custom metrics and right-sizing moved to a
  new **Metrics** tab (`#/apps/<id>/metrics`, `flotila open -metrics`)
  (#600).
- UI: change one env variable on the app's Settings tab (add, replace or
  remove, also per service) as one PATCH and one deploy; each Settings
  card's **Edit** opens the form at that section. The app, environment and
  database headers keep one primary action (Deploy/Redeploy, New app, Back
  up now) and move the rest into a keyboard-accessible **⋯** menu. An
  empty environment offers App, Template and Database with a small
  **Import…** menu (#606).
- Command palette: actions for the page you are on (an app's rollback, restart, redeploy, pause/resume, scale, env variable, URLs and tabs; a database's connection command, SQL console and backups; new apps and databases in an environment), `.` for those alone, jump keys `g o`/`g p`/`g l`/`g e`/`g s` and a `?` list of shortcuts (#604).
- Project settings are split into sections (General & environments, Domains & certificates, Env & secrets, Deploy safety, Previews, Cost & usage, Notifications & reports, Integrations, Danger zone), each at its own address `#/p/<project>/settings/<section>`, with a rail on wide screens and a select on narrow ones; the old address opens General, the command palette finds each section and card by name, and links into settings land on the right card (#601).
- CLI: `flotila link` remembers a directory's app in `.flotila/link`, so
  commands need no `-a` (else the single app of `flotila.yaml`); `flotila
  login` signs in through the browser: approve the code it shows and it gets
  its own API token `cli@<host>` (`-token` still pastes one) (#607).
- UI polish (#608): on a fresh cluster the sidebar leaves out Rollouts, Watches, Incidents and On-call until there is something in them (`GET /api/system` `features` gains `rollouts`, `watches`, `oncall`, `incidents`; the pages stay in the command palette); the release line no longer runs into the last sidebar item; freeze, approval and canary banners on the app page are one line each and expand on click (and "12:00 AM (holidays)" gets its space, as does text after a condition elsewhere in the UI, such as "acknowledged by"); the template's "After the deploy" card fills in the form's values as you type instead of showing `${domain}`; Nomad words in buttons and empty states (allocations, jobs) become plain ones with the Nomad term in a tooltip.

## [0.29.0] - 2026-12-23

A fix release from a live check of v0.27's security changes on a real
cluster: the outbound guard, capped tokens, the SQL console, file copy and
terminal recording all behave as documented (`test/bootstrap/security.sh`),
and the check found missing ACL paths for several features.

### Breaking / action needed

- Re-run `bootstrap.sh` (or `install.sh`) on the first node: it applies
  the control plane's ACL policy with the paths below.

### Fixed

- On clusters with Nomad ACLs (every `bootstrap.sh` cluster), log drains
  and log exclusion filters failed to save, and database dumps, imports of
  external databases, major version upgrades and pinned backups failed to
  start, with "403 (Permission denied)": the control plane's policy lacked
  their variables in `flotila-system`. A unit test now checks every
  variable the control plane writes against the policy (#582).

## [0.28.0] - 2026-12-23

Isolation between projects: each project gets its own build registry
logins, node pools can be reserved per project, containers of one project
can be kept off another project's ports, and the control plane no longer
reaches the Nomad management token. Short-lived join tokens for new nodes,
and the last pages and cards with proper loading, error and empty states.

### Breaking / action needed

- Re-run `bootstrap.sh` on the first node, then on the others. It moves
  the Raft snapshot job to the new namespace `flotila-ops` (removing the
  old one and its token in `flotila-system`), replaces the join signing
  key with an ECDSA P-256 key (join tokens are now ES256: Nomad's JWT auth
  method refuses Ed25519 keys), and installs node agent version 2, which
  network isolation needs on every node. Until then the Components page
  marks the snapshot job degraded and Add node warns that its token never
  expires.
- The app backup kind `volume` (a host path) is now set or changed only by
  a global admin, and the path must be clean.
- The managed build registry: the control plane re-registers an older
  registry job once and moves apps' pull credentials to per-project logins
  without a redeploy; builds use the new logins from their next start.
- Built with Go 1.27.5.

### Security

- Build registry logins per project (#583): a push login for the project's
  builds and a read-only pull login for its apps, limited by zot's access
  control to `<project>--**`; rotation by a project admin; Build registry
  logins card on the project page.
- Node pool policies (#571): a guardrail policy's `node_pools` with
  `{project}` reserves pools per project; global policies get a
  `projects` field.
- Join tokens for new nodes (#572): `POST /api/cluster/join` and
  `bootstrap.sh --join-command` sign a 24-hour JWT for each command,
  exchanged through the Nomad auth method `flotila-join`, instead of a
  token that never expires.
- The Nomad management token out of the control plane's reach (#578): the
  snapshot job uses its workload identity with a snapshot-only policy in
  `flotila-ops`, where the control plane only lists and reads jobs; a
  render test refuses privileged settings and host mounts in every job
  flotila renders.
- Network isolation between projects (#579), opt-in: iptables rules in
  Docker's `DOCKER-USER` chain, applied by the node agent from a document
  the control plane computes from Nomad's allocations; modes off, audit
  (counts what would be dropped) and enforce; a dry-run report of cut
  links and unknown jobs, trusted jobs, per-node state on the Cluster page.
  See [Network isolation](https://flotila.dev/guide/network-isolation).

### Fixed

- Loading, error and empty states on about 50 more cards, dialogs, forms
  and detail pages (#580). Contacts, the on-call calendar feed and the
  session and two-factor policies no longer offer a save over empty data
  after a failed load.
- Dependency updates for reported vulnerabilities (Go 1.27.5, etree, the
  Terraform provider's x/net, grpc, x/text).

## [0.27.0] - 2026-12-23

A security pass: authentication, exec and the SQL console, and outbound
requests were reviewed and fixed, parsers are fuzzed, and the security
model is written down.

### Breaking / action needed

- Outbound requests to private networks are now refused by default for
  project webhooks and status page subscriber webhooks, uptime checks,
  users' contact methods, GitOps URL sources and log drains. Upgrading
  keeps each kind that already had a private target allowed; review them
  in Users → Hardening → Outbound requests (`outbound_private` in
  `PUT /api/hardening`). Loopback, link-local and cloud metadata addresses
  and Nomad/Consul ports are always refused.
- Guarded outbound requests ignore `HTTP_PROXY`/`HTTPS_PROXY`.
- Uptime checks follow at most 5 redirects and never from https to http;
  a DNS check can no longer use Consul DNS (port 8600) as its resolver.
- An API token limited to a role below admin can no longer create tokens;
  a token created by an expiring token expires no later than it.
- The SQL console refuses psql backslash commands and the mysql/mariadb
  client commands (`\!`, `system`, `pager`, `tee`) with 422.
- A cron entry that can never run is refused ("never matches").

### Security

- Authentication review (#551): capped tokens could mint uncapped ones;
  sign-in limits and history trusted `X-Forwarded-For` from any client;
  an edge sign-in host check allowed a redirect with a code; SSO with an
  empty subject; second-factor codes used twice across replicas; SCIM
  group members limited to the provider's users. Role and scope of about
  40 sensitive routes are pinned by a test.
- Exec, terminal, proxy and file copy review (#552): the SQL console
  could run client commands outside SQL; file copy downloads pass `--`
  to tar; `flotila cp` extracts through `os.Root` and compares symlink
  names without case; required terminal recording fails closed.
- Outbound request guard (#553): `internal/netguard` checks the address
  at connect time (DNS rebinding, redirects), caps redirects and response
  sizes; private networks per kind as an admin opt-in.
- Fuzz tests for 24 parsers (#554); found and fixed: some strings lost or
  refused when writing flotila.yaml (a new YAML writer, list items now
  indented under their key) and cron entries that never match.
- Security model in the docs: what flotila protects, trust boundaries,
  who is trusted with what, known limits, a hardening checklist (#556).

## [0.26.0] - 2026-12-23

The UI, checked page by page: every page has a real empty, loading and
error state, the forms show the basics first, large fleets stay fast, and
the UI works from the keyboard and with a screen reader. Three headless
browser scripts keep it that way.

### Breaking / action needed

- None. Colours of muted text, links and status chips are a little darker
  in the light theme (WCAG AA contrast).

### Features

- Empty, loading and error states on every page: one loading skeleton,
  errors with the API's message and Retry, 403 says which role or token
  scope is needed, 409/412/423/503 explained; `?mock&fail=` and
  `?mock&slow=` to see them (#546).
- App and database forms: the basic settings first, the rest in groups
  with "N set" chips and a settings search (#547).
- Accessibility: WCAG AA contrast in both themes, dialogs keep and return
  focus, the narrow menu and toasts work with a keyboard and screen
  readers, charts have a text summary; `test/ui/a11y.mjs` checks every
  page (#548).
- Large fleets: `GET /api/apps`, `/api/dbs` and `/api/projects` read the
  records in one pass, `GET /api/apps` includes `databases`, long lists
  are paged; `?mock&large` and `test/ui/perf.mjs` (#549).
- `test/ui/visual.mjs`: screenshots of 81 page/theme/width combinations
  compared with baselines (#550).

## [0.25.0] - 2026-12-23

Verified in the real world: the install, a three-server cluster, upgrades
through releases and disaster recovery were run end to end on bare
machines, and a browser walked a new user's first fifteen minutes. What
they found is fixed here.

### Breaking / action needed

- Run bootstrap.sh again on **every** node after upgrading the first one
  (as the upgrading guide says): it raises Nomad's client GC threshold to
  90% and gives nodes that joined before the cluster had a build registry
  its address. Nomad restarts on each node (tasks keep running).

### Features

- `test/bootstrap/fresh.sh`: three servers end to end as a new user
  builds them (#541); `upgrade-release.sh`: release to release to main
  under a request probe (#542); `dr.sh` checks the platform components
  come back (#543); `test/ui/first-run.mjs`: the first run scripted in a
  headless browser (#544).
- Health checks on a fresh cluster warn only about what to act on; a Let's
  Encrypt staging certificate warns instead of failing (#545).

### Fixes

- Disaster recovery: after `bootstrap.sh --restore` the build registry,
  central logs and metrics no longer stay pending forever waiting for
  their copies on the lost nodes (#543).
- Nomad clients set up by bootstrap.sh keep finished allocations until the
  disk is 90% full (Nomad's default 80% removed them at once, so flotila
  could not read one-shot jobs' output such as backup lists); run
  bootstrap.sh again on each node to apply it.
- Nodes that joined before the cluster had a build registry (clusters
  upgraded from v0.23 or older) learn its address when bootstrap.sh runs
  again on them; before, Docker on those nodes could not pull built
  images (#542).
- UI, found by the first-run walk (#544): Setup kept the two-factor offer
  after creating the admin, focus follows Skip/Next, an app from a
  template with volumes no longer shows an error untouched, missing spaces
  after conditional text, an empty environment offers a database.
- Docs: sidecar tasks do not share the app's network namespace (#497).

## [0.24.1] - 2026-12-22

Fixes found by running the single-node install end to end.

### Fixes

- bootstrap.sh: writing the build registry into Docker's
  `insecure-registries` and reloading Docker dropped Docker's built-in
  loopback entry (127.0.0.0/8); images from a registry on 127.0.0.1 then
  failed to pull until Docker restarted. The list now carries 127.0.0.0/8.
- Health checks: a fresh cluster no longer warns about restore drills
  (no databases yet) or platform jobs not re-rendered (none exist yet).
- `test/bootstrap/single.sh` passes `LOGS_MAX_DISK_MB` through and checks
  the summary's NO BACKUPS box.

## [0.24.0] - 2026-12-22

Production readiness: a one-command install on one server, backups and a
build registry from the start, a guided first run, hardening, and docs for
going to production.

### Breaking / action needed

- The control plane refuses to start without `FLOTILA_TOKEN` unless
  `FLOTILA_DEV=true` (local development only). The job file and install.sh
  always set it; check your own deployments.
- The managed build registry gets a second, read-only login (`flotila-pull`)
  that nodes and apps pull with; the push login stays with builds and the
  control plane. Update the registry on the Components page so zot applies
  the read-only policy.
- The `backups` health check now fails at once when no backup repository is
  set (before: after 48 hours). Set one on the System page or with
  `bootstrap.sh --backup-repo`.
- To use the admin allowlist, update the edge on the Components page (or
  re-run bootstrap.sh) first.
- The databases guide is split into topic pages; old links land on an
  overview with a list of the moved sections.

### Added

- One-server install: a first node with only a public IPv4 runs as a single
  node; a preflight checks memory, disk, ports, outbound access, clock and
  DNS before anything is installed; fresh nodes get a Nomad `reserved`
  block; the run ends with a summary of what is still to set up (#507).
- The primary backup repository in the API and the System page, bootstrap.sh
  `--backup-repo` flags, a NO BACKUPS warning and save-time warnings (#508).
- First-run setup: the install token opens a Setup page (your admin with
  two-factor, backups, a notification channel, the registry, a first
  project) and an Overview checklist (#509).
- bootstrap.sh installs the build registry on the first node's private
  address, so git builds work on a fresh cluster (`--no-registry` leaves it
  out); the app form explains when builds are off (#510).
- A getting-started tutorial, a regrouped docs sidebar and a CLI installer at
  `https://flotila.dev/cli.sh` (#511).
- A production guide: sizing, topologies, a pre-launch checklist and
  monitoring flotila itself (#512).
- Hardening: a break-glass mode for the root token (a reason per use and a
  `root_token_used` notification), an admin allowlist on flotila's own edge
  route (`--admin-allow`), `bootstrap.sh --rotate-token` and a hardening
  guide (#513).
- A new landing page and README (#515).
- A grouped UI sidebar that leaves out parts not set up yet (#516).
- The longest guide pages split and organised by task (#517).
- This changelog, SECURITY.md and a stability statement (#518).

### Changed

- The integration test runs in four parallel CI jobs (#488).

## [0.23.0] - 2026-12-22

### Breaking / action needed

- Update the edge on the Components page: its job file changed for client
  certificates, and `client_auth` is refused until the edge runs the new file.
- Optional: install continuous profiling on the Components page (or
  `PROFILING=true` with install.sh).

### Added

- Project dashboards: a grid of metric, check, SLO, log and usage panels per project, also in `flotila.yaml` (#478).
- Continuous profiling with Pyroscope as an optional component; flame graphs on the app's Profiles tab (#479).
- DigitalOcean in cluster autoscaling groups (#480).
- Managed DNS records for app domains at Cloudflare, Route 53, Hetzner or DigitalOcean (#481).
- License policy from SBOMs, per project or cluster-wide, with violations on the Security page (#482).
- Client certificate authentication at the edge per web service (`client_auth`) (#483).
- Redpanda as a Kafka-compatible service kind with SASL users, links and topic insights (#484).
- Notification message templates per channel and event kind (#485).
- Audit log streaming to syslog (TLS), an S3 bucket or an HTTP endpoint (#486).

### Changed

- The integration test runs in four parallel CI jobs (#488).

## [0.22.0] - 2026-12-22

### Breaking / action needed

- Re-apply the control plane's ACL policy before replacing the image:
  `nomad acl policy apply flotila-cp deploy/acl/flotila-cp.hcl` (new
  variable paths for repository checks and key rotation).
- Reinstall the log collector on the Components page (its job file changed
  for log exclusions).
- After a backup key rotation, update `RESTIC_PASSWORD` in
  `/etc/flotila/backup.env` on the nodes, which `bootstrap.sh --restore` reads.

### Added

- Autoscaling on custom metrics and on the queue depth of a linked redis, valkey or rabbitmq (#469).
- Release pipelines that promote an image from stage to stage after a soak time; `flotila pipeline` (#470).
- Encrypted env values in `flotila.yaml` with `flotila seal` and a project's seal key (#471).
- SSO group mapping from OpenID Connect and SAML to teams and project roles (#472).
- Scheduled `restic check` of the backup repositories and rotation of the repository password (#473).
- GitOps plan comments on pull requests that change the followed `flotila.yaml` (#474).
- Log exclusion filters (`log_exclusions`) that drop or sample lines in the log collector (#475).
- Idle app report with savings and an `app_idle` notification (#476).
- One-click templates: Paperless-ngx, NocoDB, Baserow, Docmost, Immich and Actual Budget (#477).

## [0.21.0] - 2026-12-22

### Breaking / action needed

- None. To allow kill timeouts above 30 s on existing nodes, add
  `max_kill_timeout = "30m"` to the Nomad client config (new nodes made by
  `bootstrap.sh` get it).

### Added

- Graceful shutdown per service: stop timeout, signal and a delay out of the edge (`shutdown`) (#461).
- Database health alerts `db_connections`, `db_long_transaction` and `db_replication_lag` with a Health card (#462).
- Import an external postgres, mysql, mariadb, mongodb, redis or valkey database from a URL; `flotila db import` (#463).
- Optimistic concurrency (`ETag`/`If-Match`, 412 on a conflict) and `Idempotency-Key` on creating POSTs (#464).
- Node meta on the Cluster page; `flotila nodes meta` (#465).
- On-call calendars: iCalendar export of schedules and a personal feed of own shifts (#466).
- Matrix and Opsgenie notification channels (#467).
- Deploy markers on metric charts (#468).

### Changed

- CI: self-contained late integration steps can run in the first half (#460).

## [0.20.0] - 2026-12-22

### Breaking / action needed

- A deleted app or database now goes to the project's trash, and its name
  cannot be reused until the entry is restored or purged. Use
  `?purge=true` (project admin), the trash's purge or `trash_days: 0` for
  the old immediate delete.

### Added

- Trash for deleted apps and databases, kept for `trash_days` (default 7); `flotila trash` (#442).
- OpenAPI 3.1 description at `GET /api/openapi.json` (#443).
- Import from Heroku (Procfile + app.json) and Render (render.yaml) (#444).
- GPUs (`gpu`) and ephemeral disk (`disk_mb`) per service, counted by quotas and pricing (#445).
- Database minor version updates (`updates.minor`) in a maintenance window (#446).
- Per-service environment variables, write-only like app env (#447).
- Terraform data sources `flotila_project`, `flotila_environment`, `flotila_app`, `flotila_apps` and `flotila_database` (#448).
- Environment schedules: pause and resume an environment's apps on cron entries (#449).
- Cron job run history with `cron_slow` and `cron_missed` alerts (#450).

### Fixed

- Listing an app's cron jobs asks Nomad for their meta, so removing an app removes all its cron jobs again.

## [0.19.0] - 2026-12-22

### Breaking / action needed

- None. To use UDP services on existing edge nodes, re-run `bootstrap.sh`
  there to open the UDP range in their firewall.

### Added

- API token scopes for tokens and CI trust rules (#424).
- App and database notes in Markdown with history (#425).
- Multi-platform builds (`source.platforms`) (#426).
- Scheduled database refresh from another database's latest backup (#427).
- UDP services at the edge (`udp_port`) (#428).
- Qdrant as a vector database kind (#429).
- Bulk actions on up to 50 apps; `flotila apps bulk` (#430).
- API rate limits per credential and per address, 429 + `Retry-After` (#431).
- Stale secret reminders (`secrets.max_age_days`) (#432).

## [0.18.0] - 2026-12-22

### Breaking / action needed

- None.

### Added

- Scheduled deploys; `flotila deploy -at` (#406).
- Registry webhooks (Docker Hub, GHCR, Harbor, Quay, generic) for deploy hooks (#407).
- Request body limit and proxy timeouts per web service (`limits`) (#408).
- Database configuration parameters (`params`) from typed allow lists (#409).
- Saved log searches, private or per project, and `log_match` rules from them (#410).
- Pause and resume an app; `flotila apps pause|resume` (#411).
- One-click templates: Grafana, Vaultwarden, Nextcloud, Mattermost, PocketBase and Forgejo (#412).
- Cluster-wide two-factor policy (#413).
- Apps that deploy another app's builds (`source.from_app`) (#414).

## [0.17.0] - 2026-12-21

### Breaking / action needed

- If you installed the edge from Components, install it again there before
  using redirects or rewrites (its job file changed, its image did not).
- After the upgrade every backup, drill and WAL job is re-registered once,
  so each WAL stream restarts once.
- Environment names starting with `br-` are reserved for branch previews;
  existing ones keep working.

### Added

- Re-rendered platform jobs (backup, drill, WAL) after a control-plane upgrade (#388).
- Database users made by hand; `flotila db users`, Terraform `flotila_database_user` (#390).
- Path redirects and rewrites at the edge (#391).
- `flotila top` and a Live usage card (#392).
- Branch previews (`previews.branches`) (#393).
- Scheduled node maintenance (#394).
- Restore single tables from a backup (#395).
- Multi-step HTTP uptime checks (#396).

### Fixed

- Copying an environment whose app used domain-only settings no longer fails; the copy lists what it left out (#389).

## [0.16.0] - 2026-12-21

### Breaking / action needed

- Backup jobs keep pinned snapshots once this version renders them again:
  save a database (or its backup settings) once before relying on a pin
  made right after the upgrade.
- Optional: set `FLOTILA_TRUSTED_PROXIES` in `nomad/jobs/flotila` only if a
  proxy outside private ranges sits in front of the control plane and you
  use token IP allowlists.

### Added

- Build watch paths (`source.watch_paths`) for monorepos (#370).
- Build arguments and build secrets (#371).
- DNS uptime checks and JSON assertions (#372).
- Notification channels: Mattermost, Google Chat, Gotify and Pushover (#373).
- Postgres extensions per database (`pg_extensions`) (#374).
- Token IP allowlists and a session policy (#375).
- Clone an app into another environment or project; `flotila apps clone` (#376).
- Sidecar and init tasks per service (#377).
- Pinned backups that retention keeps (#378).

## [0.15.0] - 2026-12-21

### Breaking / action needed

- HTTPS uptime checks now fail on an invalid certificate; set `ignore_tls`
  on checks of sites with self-signed certificates.
- If you installed the edge from Components, install it again there before
  using CORS, uploaded certificates or `ignore_tls` at edge locations.
- `memory_max_mb` needs Nomad's memory oversubscription:
  `nomad operator scheduler set-config -memory-oversubscription=true`.

### Added

- CORS per service at the edge (#352).
- Own TLS certificates per domain (#353).
- EXPLAIN in the SQL console; `flotila db query` (#354).
- Valkey as a database kind (#355).
- Global search and command palette (Ctrl/⌘K) (#356).
- TLS certificate checks and expiry in uptime checks (#357).
- `flotila cp` and the terminal's Files dialog (#358).
- Required approvals in protected environments (#359).
- Memory above the reservation (`memory_max_mb`) (#360).

## [0.14.0] - 2026-12-21

### Breaking / action needed

- The ACL policy changed. If you upgrade other than with `bootstrap.sh`,
  Cluster → Upgrades or `deploy/install.sh`, apply it yourself:
  `nomad acl policy apply -namespace default -job flotila flotila-cp deploy/acl/flotila-cp.hcl`.
- Install again from Components, if installed there: the edge (before any
  service gets a `path`), the build registry (zot keeps every tag; the old
  `keep_tags`/`keep_pulled_days` settings are no longer used) and the
  autoscaler and metrics.
- Two apps can no longer be saved with the same domain unless they use
  distinct paths; existing routes keep working.
- A new database can no longer be named like its server's own databases
  (`postgres`, `mysql`, `sys`, `admin`, `config`, `local`, …).

### Added

- Several services on one domain by path (`path`, `strip_prefix`) (#336).
- Response headers per service at the edge (#335).
- RabbitMQ as a service kind (#342).
- Database schema browser (#338).
- Redis key browser (#337).
- Import a `.env` file; `flotila env import` (#339).
- Build image retention (`source.keep_images`) (#340).
- Control plane metrics at `GET /metrics` (#341).

### Fixed

- Database names that are a server's own schema are refused (#332).

## [0.13.0] - 2026-12-21

### Breaking / action needed

- Install the edge component again from Components for private status
  pages on their own domains.
- MariaDB statement statistics and unused indexes need Query insights
  (`"insights": true`), which restarts the database.
- Resolved incidents are kept for 90 days (with a postmortem: until it is deleted).

### Added

- Private status pages (password or project sign-in) (#314).
- Config files per service (`files`) (#315).
- API token expiry and unused token report (#316).
- Health check types: HTTP, gRPC, TCP and command (#317).
- Postgres maintenance: bloat, vacuum and scheduled `VACUUM (ANALYZE)` (#318).
- MySQL and MariaDB insights (#319).
- MongoDB insights (#320).
- Incident timelines and postmortems (#321).
- User invitations; `flotila invites` (#322).

## [0.12.0] - 2026-12-20

### Breaking / action needed

- Install the Autoscaler and metrics component again from Components to
  scrape custom app metrics.
- Deploys made before this release have no `by`, so "only my deploys"
  does not match them.

### Added

- Volume size quotas (`volume_gb`) (#295).
- Redis insights (#296).
- Custom app metrics and `metric` alert rules (#297).
- Inbound alerts from Alertmanager, Grafana and generic webhooks (#298).
- Sign-in history and new-device alerts (#299).
- One-click templates: Metabase, Gitea, listmonk, Outline and Directus (#300).
- Shell completion and `flotila open` (#301).
- Status page feeds, `status.json`, an embeddable widget and a badge (#302).
- Personal notification preferences with quiet hours (#303).

## [0.11.0] - 2026-12-20

### Breaking / action needed

- Install the edge job again from Components for uptime checks from the
  edge nodes.
- Volume sizes need Docker's `volumes.enabled` on the clients.
- Masked dumps need the database's memory once more while they run.
- Deployers on databases with masking rules now get only masked dumps.

### Added

- Compare and promote environments; `flotila env diff`, `flotila promote` (#278).
- Masked dumps (#269).
- Start order (`depends_on`) (#279).
- Volume sizes, the `volume_high` alert and real sizes in costs (#280).
- Status badges (#281).
- Monthly cost reports (#282).
- Save an app as a template (#283).
- Status page branding (#284).
- Uptime checks from the edge nodes (`locations`, `down_when`) (#285).

## [0.10.0] - 2026-12-20

### Breaking / action needed

- The edge job file changed (`ACCESS_LOG` for traffic analytics); apply
  the update Components offers.
- Traffic analytics needs central logs and the access log on, which adds a
  line per request to central logs.
- Status page subscriptions by email need an email channel on the page.
- Before rolling back to v0.9.0, revoke temporary credentials and finish
  or remove copies whose volumes are being filled.

### Added

- Deploy failure explanations (#255).
- Traffic analytics from the edge's access log (#256).
- Status page subscribers and scheduled maintenance (#257).
- Deploy hooks; `flotila hooks`, Terraform `flotila_deploy_hook` (#258).
- Temporary database credentials; `flotila db connect` (#259).
- Data masking for database copies (#260).
- Platform health checks and `flotila doctor` (#261).
- Project digests (#262).
- Volume data in previews and environment copies (#263).

## [0.9.0] - 2026-12-20

### Breaking / action needed

- Acknowledge links of on-call pages need flotila's public address, set
  under On-call → Acknowledge links.
- Log rules need the central logs component; the build cache needs a
  build registry.

### Added

- On-call schedules and escalation policies (#241).
- Log-based alert rules (`log_match`) (#238).
- Heartbeat checks (#237).
- Deploy history with diffs (#242).
- SQL console (#239).
- S3 storage browser (#240).
- Database dumps; `flotila db dump` (#243).
- Backups of service volumes (`backup.kind: volumes`) (#236).
- Build cache in the registry (#244).

## [0.8.0] - 2026-12-20

### Breaking / action needed

- Upgrade the edge (done by the upgrade) before turning on sign-in with
  flotila for a service: an older edge serves the site without sign-in.
- Terminal recording needs central logs; a project that requires
  recording refuses terminals without it.

### Added

- GitOps: a project follows a `flotila.yaml` in a repository; `flotila gitops`, Terraform `flotila_gitops` (#215).
- Sign-in with flotila at the edge (#216).
- Database users per app (#217).
- Ephemeral environments with a TTL (#218).
- DORA metrics (#219).
- Cost budgets with alerts (#220).
- Terminal session recording (#221).
- Service map (#222).
- PostGIS and TimescaleDB for postgres (#223).
- Custom domains with ownership verification (#224).

## [0.7.0] - 2026-12-19

### Breaking / action needed

- The WAF needs edge image `2.11-5`: update the edge on the Components page
  before turning the WAF on.
- The control plane refreshes Sigstore's trust root from
  `tuf-repo-cdn.sigstore.dev`; set `FLOTILA_SIGSTORE_TUF` to a mirror or
  `off` without internet access.

### Added

- Deploy verification with automatic rollback (#189).
- Guardrail policies (#190).
- Preview data from a backup or a seed command (#191).
- `flotila init` (#192).
- GitHub deployments (#193).
- Database password rotation (#194).
- Just-in-time access; `flotila access` (#195).
- Tamper-evident event log: hash chain, verify and export (#196).
- Service level objectives with burn alerts (#197).
- Web application firewall (OWASP CRS through Coraza) (#198).
- Cost estimates (#199).
- Keyless image signatures with Sigstore (#181).

## [0.6.0] - 2026-12-19

### Breaking / action needed

- Reinstall the log collector on the Components page for log drains.
- Keyless CI deploys are off until `FLOTILA_OIDC=true` is set on the
  control plane.

### Added

- Keyless CI deploys with OIDC ID tokens (#161).
- Passkeys and active sessions (#162).
- Deploy freezes (#159); deploy approvals ask for `force` when stale and hold pushed builds (#157).
- Env history and rollback (#160).
- `flotila proxy` (#163).
- Config in the repository (`source.config_path`) (#164).
- SBOMs and image signatures (#165).
- Placement: node pools and spread (#166).
- Log drains (#167).
- Database major version upgrades; `flotila db upgrade` (#168).
- Right-sizing (#169).

## [0.5.0] - 2026-12-18

### Breaking / action needed

- The ACL policy and the edge job and image (`2.11-4`) changed: upgrade
  with `bootstrap.sh`, Cluster → Upgrades or `deploy/install.sh`.
- Clusters run on, and CI tests, Nomad 2.1.1 and Consul 2.1.1.

### Added

- Deploy approvals for protected environments (#148).
- Scheduled scaling (#146).
- Rate limiting at the edge (#147).
- Static sites (`source.static`) (#136).
- Postgres query insights (#134).
- Weekly and monthly backup retention and a second backup repository (#135).
- Notification channels: Microsoft Teams, email over SMTP, ntfy and PagerDuty (#145).

## [0.4.0] - 2026-12-18

### Breaking / action needed

- Swapping only the control-plane image is not enough: run the release's
  `bootstrap.sh` or `deploy/install.sh`. The ACL policy, the edge job and
  image (`2.11-3`), the autoscaler and registry jobs changed; a node agent
  (`flotila-agent`) and central logs jobs are added (`CENTRAL_LOGS=false`
  leaves the logs out).
- Tracing is off by default (`TRACING=true` or Components).

### Added

- Databases and services: MariaDB, MongoDB, libSQL, pgvector, ClickHouse, S3 storage (Garage), Meilisearch and NATS (#65, #123).
- Postgres replicas with promote and resync (#64), automatic failover (#131), PgBouncer (#130); MySQL/MariaDB read replicas (#132).
- Postgres point-in-time recovery and restore drills.
- Canary and blue-green deploys (#66).
- Start timeout per service (#142).
- Sleeping idle apps (#133).
- Release command (#141), one-off runs and the developer CLI.
- Railpack builds, deploys from a local directory, GitHub App, GitLab and Gitea/Forgejo connections.
- Env groups and references; external secrets from Vault, 1Password Connect and Infisical (#73).
- Central logs, tracing (#69), metrics history, alert rules, uptime checks and status pages, event log with signed webhooks.
- Edge: CrowdSec, maintenance mode and error pages, edge DNS, the Edge page.
- Roles per project, teams, limited API tokens, project quotas, SAML and SCIM (#72).
- Components and Cluster pages, rolling upgrades through a node agent, image scanning with Trivy.
- Template registries (#125) and an MCP endpoint for AI agents.

## [0.3.0] - 2026-12-11

### Breaking / action needed

- Swapping only the control-plane image is not enough: the ACL policy, the
  edge job and image (`2.11-2`), the edge nodes' firewall (10000-10999) and
  a new `flotila-autoscaler` job changed.
- Each app gets a new job version at its next deploy (registry credentials
  are rendered); running apps are not restarted by the upgrade.

### Added

- Cluster autoscaling on Hetzner Cloud.
- App autoscaling with the Nomad Autoscaler.
- Edge access rules: redirects, IP allowlists, basic auth, client IP behind a CDN.
- TCP services at the edge (`tcp_port`).
- Alerts: node down, service down, crash loop, high memory, full disk.
- Disaster recovery: `bootstrap.sh --restore`.
- Private registry credentials per host.

## [0.2.0] - 2026-12-10

### Breaking / action needed

- None.

### Added

- Cron jobs per app.
- `bootstrap.sh`: mTLS, host firewall, pinned versions, backups, ACME staging; Consul ACLs deny by default.
- The edge image is versioned on its own; releases no longer compile Caddy.

## [0.1.0] - 2026-12-10

First release: sign-in (2FA, SSO), import from docker-compose, install
from a bare server, and the documentation site.

## Terraform provider

The Terraform provider is released separately on `terraform-provider/v*`
tags to the [Terraform Registry](https://registry.terraform.io/providers/pipozzz/flotila)
through the mirror repository
[pipozzz/terraform-provider-flotila](https://github.com/pipozzz/terraform-provider-flotila);
its changes ship with the flotila release that adds them above.

[Unreleased]: https://github.com/pipozzz/flotila/compare/v0.36.0...HEAD
[0.36.0]: https://github.com/pipozzz/flotila/releases/tag/v0.36.0
[0.35.0]: https://github.com/pipozzz/flotila/releases/tag/v0.35.0
[0.34.0]: https://github.com/pipozzz/flotila/releases/tag/v0.34.0
[0.33.0]: https://github.com/pipozzz/flotila/releases/tag/v0.33.0
[0.32.0]: https://github.com/pipozzz/flotila/releases/tag/v0.32.0
[0.31.0]: https://github.com/pipozzz/flotila/releases/tag/v0.31.0
[0.30.0]: https://github.com/pipozzz/flotila/releases/tag/v0.30.0
[0.29.0]: https://github.com/pipozzz/flotila/releases/tag/v0.29.0
[0.28.0]: https://github.com/pipozzz/flotila/releases/tag/v0.28.0
[0.27.0]: https://github.com/pipozzz/flotila/releases/tag/v0.27.0
[0.26.0]: https://github.com/pipozzz/flotila/releases/tag/v0.26.0
[0.25.0]: https://github.com/pipozzz/flotila/releases/tag/v0.25.0
[0.24.1]: https://github.com/pipozzz/flotila/releases/tag/v0.24.1
[0.24.0]: https://github.com/pipozzz/flotila/releases/tag/v0.24.0
[0.23.0]: https://github.com/pipozzz/flotila/releases/tag/v0.23.0
[0.22.0]: https://github.com/pipozzz/flotila/releases/tag/v0.22.0
[0.21.0]: https://github.com/pipozzz/flotila/releases/tag/v0.21.0
[0.20.0]: https://github.com/pipozzz/flotila/releases/tag/v0.20.0
[0.19.0]: https://github.com/pipozzz/flotila/releases/tag/v0.19.0
[0.18.0]: https://github.com/pipozzz/flotila/releases/tag/v0.18.0
[0.17.0]: https://github.com/pipozzz/flotila/releases/tag/v0.17.0
[0.16.0]: https://github.com/pipozzz/flotila/releases/tag/v0.16.0
[0.15.0]: https://github.com/pipozzz/flotila/releases/tag/v0.15.0
[0.14.0]: https://github.com/pipozzz/flotila/releases/tag/v0.14.0
[0.13.0]: https://github.com/pipozzz/flotila/releases/tag/v0.13.0
[0.12.0]: https://github.com/pipozzz/flotila/releases/tag/v0.12.0
[0.11.0]: https://github.com/pipozzz/flotila/releases/tag/v0.11.0
[0.10.0]: https://github.com/pipozzz/flotila/releases/tag/v0.10.0
[0.9.0]: https://github.com/pipozzz/flotila/releases/tag/v0.9.0
[0.8.0]: https://github.com/pipozzz/flotila/releases/tag/v0.8.0
[0.7.0]: https://github.com/pipozzz/flotila/releases/tag/v0.7.0
[0.6.0]: https://github.com/pipozzz/flotila/releases/tag/v0.6.0
[0.5.0]: https://github.com/pipozzz/flotila/releases/tag/v0.5.0
[0.4.0]: https://github.com/pipozzz/flotila/releases/tag/v0.4.0
[0.3.0]: https://github.com/pipozzz/flotila/releases/tag/v0.3.0
[0.2.0]: https://github.com/pipozzz/flotila/releases/tag/v0.2.0
[0.1.0]: https://github.com/pipozzz/flotila/releases/tag/v0.1.0
