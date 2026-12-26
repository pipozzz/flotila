# Upgrading

A release can change more than the control plane's image: its ACL policy,
the edge job and its image, the autoscaler and snapshot jobs, or the host
firewall. Upgrade with the release's own scripts, which apply all of it.
The release notes say what changed and whether anything else is needed;
[CHANGELOG.md](https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md)
lists every release's **Breaking / action needed** items, and
[Stability](/reference/stability) says what a 0.x release may change.

## Clusters made with bootstrap.sh

From the UI: **Cluster → Upgrades → flotila** does what follows, node by
node, through the node agents (bootstrap.sh v0.4.0 and newer; see
[Cluster](/guide/cluster#upgrades)). By hand:

On the first node, run bootstrap.sh with the new version:

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --version 0.3.0
```

`--version latest` takes the newest release. Without `--version`, running
it again keeps the release the cluster runs. It downloads that release's
job files and runs its `deploy/install.sh`, which updates:

- the ACL policies;
- the edge, autoscaler and snapshot jobs;
- the control plane.

Upgrading to 0.28 or newer also moves the Raft snapshot job from
`flotila-system` to `flotila-ops`, where it saves with its own workload
identity, and removes the Nomad management token earlier releases stored
for it (`nomad/jobs/flotila-snapshot` in `flotila-system`); see
[Disaster recovery](/guide/disaster-recovery#the-snapshot-job). Until this
runs, the Components page marks the job as degraded.

Your settings (domain, email, backups) are kept.

Then run bootstrap.sh again on the other nodes, without options. This
applies changes on the node itself, such as the firewall ports a release
opens. Running it again is safe and changes only what differs.

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s --
```

Nomad and Consul are not upgraded this way: bootstrap.sh installs them once
and holds the packages. **Cluster → Upgrades → Nomad and Consul** upgrades
them one node at a time, servers first. By hand: one server at a time,
following HashiCorp's upgrade guides. New nodes get the versions pinned in
bootstrap.sh.

## Other clusters

Run the new release's `deploy/install.sh` with the same environment as at
install (`NOMAD_TOKEN`, `FLOTILA_IMAGE`, `FLOTILA_TOKEN`, …). It moves an
older snapshot job the same way. Swapping only
the image (`nomad job run -var image=… deploy/jobs/flotila.nomad.hcl`) is
enough only when the release notes say only the control plane changed.
Open new firewall ports yourself (for example 10000-10999 on edge nodes
for [TCP services](/guide/edge#tcp-services)).

## During the upgrade

Control-plane replicas are replaced one at a time. The first new replica
migrates the stored data if its format changed, after backing it up under
`flotila/backup/`. Apps and databases are not restarted. The API keeps
answering reads all along. Writes on a replica that does not match the
data answer 503 with `Retry-After` for the moments in between.

When a release changes the edge's image, Caddy restarts on each edge node
in turn: requests to that node fail for a few seconds (2-5 s in the
upgrade test). With two or more edge nodes in DNS
([Edge DNS](/guide/edge#edge-dns)), clients retry the others.

Nodes that joined before the cluster had a [build
registry](/guide/builds#the-build-registry) learn its address when
bootstrap.sh runs again on them (from v0.25.0): run it on every node after
the first.

Upgrading to a release with the [outbound request
guard](/guide/hardening#outbound-requests) keeps the kinds that already had
private targets (webhooks, uptime checks, contacts, GitOps URLs, log
drains) allowed; review them in Hardening.

Some releases change what flotila puts in app jobs. An app then gets a new
job version at its next deploy, not during the upgrade itself.

## Platform jobs

flotila also renders jobs of its own from database and app records: the
backup job of a database or an app, a database's restore drill and the
WAL stream of a postgres database with point-in-time recovery, and, while
[CrowdSec](/guide/edge#crowdsec) is on, its Local API and agent jobs. A release
can change them (for example a backup's `restic forget` keeping
[pinned snapshots](/guide/database-backups#pinned-backups)), so after an upgrade
one control-plane replica renders each of them again from its record and
re-registers those that this version renders otherwise. It runs once per
version, within five minutes of the first new replica starting:

- every job carries a hash of its spec in its meta (`flotila.spec`), so a
  job that did not change is left alone (no new job version);
- only jobs that exist are re-registered; nothing is created or removed;
- a backup or drill with a run in progress is skipped and tried again
  every 30 minutes (the run keeps its spec either way);
- a WAL stream that changed restarts once, keeping the WAL it has;
- CrowdSec's jobs from v0.32 or older carry no hash: they are
  registered again once, so the Local API and the agents restart once
  (the agents then read the Docker socket through `flotila-docker` on
  nodes set up again, see [bind mounts](/guide/hardening#bind-mounts)).

The run is recorded in `flotila/rerender`. What changed goes to the
[event log](/guide/events) as `jobs_rerendered`, the
[health checks](/guide/cluster#health-checks) warn until it is done for
the running version, and the **Platform jobs** card on the Components page
shows the last run with **Re-render now**, which runs it at once (also
`POST /api/system/rerender`). Pinning a snapshot re-registers that
database's or app's backup job right away when it was rendered by an
older release.

## What's new and the update check

The control plane carries this release's
[CHANGELOG.md](https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md).
After an upgrade every user sees a **What's new** dialog once, with the
releases between the one they last saw and the one running, **Breaking /
action needed** first. The release a user saw is kept with their UI
preferences (`seen_version` in `GET /api/me/prefs`), so the dialog
follows them across browsers; an account that never saw one starts at the
release running and sees the next upgrade. The command palette's
*What's new* action and the System page show the notes at any time;
`GET /api/system/whats-new?since=0.50.0` answers the releases after a
version.

Once a day the control plane asks the GitHub releases API
(`api.github.com/repos/pipozzz/flotila/releases`) whether a newer release
is out: a plain request with no cookies, tokens or anything about the
cluster, through the [outbound request guard](/guide/hardening#outbound-requests),
by one replica under a lease. When one is, admins see *vX.Y.Z available*
in the sidebar, the System page's **Updates** card lists each newer
release with its Breaking / action needed text and a link to its notes,
the `version` [health check](/guide/cluster#health-checks) names it and
the notification channels get `flotila_update_available` once per
version (subscribed by default). `flotila version -check` prints the same
and exits 1 when a newer release is out:

```sh
flotila version -check
```

Admins turn the check off on the System page (`PUT /api/system/update`
`{"enabled": false}`) or check now (`POST /api/system/update/check`).
A control plane in dev mode never checks; set
`FLOTILA_UPDATE_CHECK_URL=off` on the `flotila` job to stop it from
asking at all, or point it at a mirror on a public address that answers
the same JSON.

## Going back

`GET /api/system` shows:

- the build version;
- the data schema the build knows, and the one stored;
- the migration history;
- the backups (admins only).

To go back to an older release, deploy it the same way, for example
`--version 0.2.0` on the first node. If the data format changed, its
replicas start read-only on the newer data. Then restore the backup taken
before the upgrade:

```sh
curl -X POST -H "Authorization: Bearer $FLOTILA_TOKEN" \
  https://admin.example.com/api/system/restore -d '{"backup":"20261210T084948-v2"}'
```

Only a release of the backup's schema version can restore it. Changes
made after the upgrade are lost; records created after it are kept.
