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

To check the new release's signatures first, run it with `--verify`
(cosign v3 on the node; see [Verify the release](/guide/install#verify-the-release)):

```sh
curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --version 0.28.0 --verify
```

The first node keeps it for later runs, so upgrades from the UI verify
too; with cosign missing or a signature that does not verify, the upgrade
stops before anything changes.

## Other clusters

Check the release first ([Verify the release](/guide/install#verify-the-release):
`cosign verify` of the image, `cosign verify-blob` of `SHA256SUMS`), then
run the new release's `deploy/install.sh` with the same environment as at
install (`NOMAD_TOKEN`, `FLOTILA_IMAGE`, `FLOTILA_TOKEN`, …). Swapping only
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
WAL stream of a postgres database with point-in-time recovery. A release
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
- a WAL stream that changed restarts once, keeping the WAL it has.

The run is recorded in `flotila/rerender`. What changed goes to the
[event log](/guide/events) as `jobs_rerendered`, the
[health checks](/guide/cluster#health-checks) warn until it is done for
the running version, and the **Platform jobs** card on the Components page
shows the last run with **Re-render now**, which runs it at once (also
`POST /api/system/rerender`). Pinning a snapshot re-registers that
database's or app's backup job right away when it was rendered by an
older release.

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
