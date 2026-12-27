# Disaster recovery

All of flotila's state lives in Nomad, and Nomad's state is in the hourly
snapshot (the job `flotila-snapshot` in the namespace `flotila-ops`, see
[Install](/guide/install) for turning backups on; [below](#the-snapshot-job)
for how it reaches Nomad). With that snapshot and the database backups, a cluster that is
gone (every server lost, a deleted cloud project) can be rebuilt on new
machines.

## What comes back

| | From | Notes |
|---|---|---|
| Projects, apps, databases, users, API tokens, SSO, notifications, templates, rollouts, cron jobs, autoscaling | Nomad snapshot | as of the last snapshot (at most an hour old) |
| App env and database passwords | Nomad snapshot | |
| Database data | the database's own backup | as of its last backup: restore it (below) |
| App volumes with `backup` | the app's backup | restore it (below) |
| App volumes without `backup` | – | lost with the nodes |
| TLS certificates | – | issued again by the edge (Let's Encrypt) |
| Images built from git | the build registry | rebuilt by the next push if its storage was on the lost nodes |
| Metrics (Prometheus), logs | – | start empty |

## Keep outside the cluster

Nothing on the cluster helps once it is gone, so keep these somewhere else
(a password manager):

- `RESTIC_REPOSITORY`, `RESTIC_PASSWORD` and the S3 keys;
- the [snapshot key](#the-snapshot-key) (`/etc/flotila/snapshot-key-*.txt`
  on the first node, until you move it): without it no snapshot opens;
- the first node's bootstrap flags (`--domain`, `--email`, `--version`);
- DNS access for the admin and app domains.

## Recovery

1. **A new first node** with the same flags as the lost cluster and
   `--restore latest`, which fetches the newest Nomad snapshot from the
   restic repository and loads it:

   ```sh
   curl -fsSL https://flotila.dev/bootstrap.sh |
     sudo env RESTIC_REPOSITORY=s3:... RESTIC_PASSWORD=... AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... \
     sh -s -- --domain admin.example.com --email ops@example.com \
     --restore latest --snapshot-key /root/snapshot-key.txt
   ```

   `--snapshot-key` is the [snapshot key](#the-snapshot-key) you kept,
   copied to the new node (delete it there afterwards). A snapshot taken
   before snapshot encryption restores without it.

   An older snapshot: `restic snapshots --tag nomad-snapshot`, then
   `restic dump <id> /alloc/data/nomad.snap > /root/nomad.snap` and
   `--restore /root/nomad.snap` (with the key of that snapshot's time).

   After loading the snapshot, bootstrap.sh resets the Nomad ACL bootstrap
   (the snapshot brings the old cluster's tokens; the new management token
   is in `/etc/flotila/nomad-management.token`) and introduces this node's
   client again. It drops the volumes of the old nodes, lets go of the
   platform components (build registry, central logs, metrics) that would
   otherwise wait for their copies on the lost nodes, and writes this
   cluster's tokens over the restored ones. Apps start again with their env;
   databases wait for their data.

2. **DNS**: point the admin and app domains (or the floating IP) at the new
   node. Certificates follow within minutes.

3. **Databases**: for each one, open it and **Save** (this creates its
   volume on a new node; the database starts empty), then, once it is
   healthy, **Backups → Restore** the newest backup. With the API:

   ```sh
   db=shop--prod--main
   curl -H "Authorization: Bearer $T" $URL/api/addons/$db | jq '.db | {kind, version, backup}' > spec.json
   curl -X PUT -H "Authorization: Bearer $T" $URL/api/addons/$db -d @spec.json
   snap=$(curl -H "Authorization: Bearer $T" $URL/api/addons/$db/backups | jq -r '.[0].id')
   # 409 until the database is healthy: retry
   curl -X POST -H "Authorization: Bearer $T" $URL/api/addons/$db/restore -d "{\"snapshot\":\"$snap\"}"
   ```

   Apps whose data lives in volumes with a `backup`: save the app, then
   restore its backup the same way (`/api/apps/{id}/backups`, `/restore`;
   kind `volumes` restores one service at a time: pass its `service`).

4. **More nodes**: run the join command that bootstrap.sh printed (or
   `--join-command`). Cluster autoscaling groups keep working, but servers
   the old cluster created at the cloud provider are not part of the new
   one: delete them in the provider's console.

5. **Tokens**: flotila users and API tokens work as before. The old
   cluster's Nomad ACL tokens are valid again (they are in the snapshot):
   revoke any that may have leaked with the old machines.

## The snapshot job

`bootstrap.sh` (through `install.sh`) runs `flotila-snapshot` in its own
namespace, `flotila-ops`. The control plane may read jobs there, so the
Components page shows its schedule and last run, but it cannot register,
change, remove or exec into them, nor read their variables.

The job's task `save` saves the snapshot with its own workload identity,
bound to the ACL policy `flotila-snapshot` (`deploy/acl/flotila-snapshot.hcl`):
the operator capability `snapshot-save`, nothing else. Its task `restic`
uploads it, with the policy `flotila-snapshot-repo`: a read of the backup
repository's settings in `flotila-system`. No Nomad management token is
stored in the cluster for it. Nomad before 2.0 saves snapshots only with a
management token: there `install.sh` keeps one in the job's variable in
`flotila-ops`, out of the control plane's reach, until Nomad is upgraded.

Releases before 0.28 ran the job in `flotila-system` with a management
token in `nomad/jobs/flotila-snapshot` there. Running `bootstrap.sh` (or
`install.sh`) of this release again moves it: the job is installed in
`flotila-ops`, the old job and the token variable are removed. Until then
the Components page shows the job as degraded with what to do. To check
by hand on the first node:

```sh
export NOMAD_TOKEN=$(sudo cat /etc/flotila/nomad-management.token)
nomad job status -namespace flotila-ops flotila-snapshot
nomad job periodic force -namespace flotila-ops flotila-snapshot   # a snapshot now
nomad var get -namespace flotila-system nomad/jobs/flotila-snapshot   # gone after the move
```

The snapshots themselves hold Nomad's whole state, including its ACL
tokens, so the job encrypts each one before restic stores it: see below.

## The snapshot key

The backup repository's password alone does not open a snapshot: the
control plane holds that password (it runs the database backups), and a
snapshot has Nomad's ACL tokens in it. So each snapshot is also encrypted
with [age](https://age-encryption.org) to a public key (the *recipient*),
and only the matching private key (the *identity*, the snapshot key) opens
it. That key is yours to keep outside the cluster.

- **Made once.** The first run of `bootstrap.sh` with a backup repository
  makes the key pair. The public half goes into the snapshot job (the
  control plane can read it, not change it); the private half is printed
  once in the summary and written, readable by root only, to
  `/etc/flotila/snapshot-key-<time>.txt`. Copy it to a password manager or
  another safe place, then delete the file on the node (bootstrap.sh
  reminds you on every run while it is still there).
- **Kept.** Later runs of `bootstrap.sh` and `install.sh`, and a cluster
  restored from a snapshot, keep the job's recipient: the same key opens
  the new cluster's snapshots.
- **Your own key.** `--snapshot-recipient age1…` encrypts to a key you made
  elsewhere (an X25519 key from `age-keygen`; plugin recipients are not
  supported), so the private half never touches the cluster.
- **A new key.** `--snapshot-recipient new` makes a new pair (or give
  another `age1…`). Snapshots taken before still need the old key: keep it
  until they have aged out (48 hours of hourly ones, 30 daily ones).
- **Without bootstrap.sh**: `install.sh` takes `SNAPSHOT_RECIPIENT=age1…`.

The file is the standard age format, so the `age` tool opens a snapshot as
well: `restic dump latest /alloc/data/nomad.snap | age -d -i key.txt >
nomad.snap` (flotila's image does the same:
`docker run --rm -i -v $PWD/key.txt:/key:ro --user 0 --entrypoint /flotila
ghcr.io/pipozzz/flotila:<version> snapshot decrypt -i /key`).

Clusters installed before snapshot encryption keep storing plain
snapshots until `bootstrap.sh` of this release runs again on the first
node; until then the Components page shows the job as *not encrypted* and
the health check `snapshots` warns.

## Practice it

`test/bootstrap/dr.sh` runs the whole drill on local containers: a cluster
with backups, an app with a secret and basic auth, a Postgres database with
rows; then every node is destroyed and a new cluster is built from the
backups, checks the data and joins another node. Results are in
`test/bootstrap/README.md`. Run the real thing on a spare machine now and
then: a backup you have never restored is a hope, not a backup.
