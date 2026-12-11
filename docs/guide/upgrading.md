# Upgrading

A release can change more than the control plane's image: its ACL policy,
the edge job and its image, the autoscaler and snapshot jobs, or the host
firewall. Upgrade with the release's own scripts, which apply all of it.
The release notes say what changed and whether anything else is needed.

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

## Other clusters

Run the new release's `deploy/install.sh` with the same environment as at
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

Some releases change what flotila puts in app jobs. An app then gets a new
job version at its next deploy, not during the upgrade itself.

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
