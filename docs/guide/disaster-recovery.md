# Disaster recovery

All of flotila's state lives in Nomad, and Nomad's state is in the hourly
snapshot (`flotila-snapshot`, see [Install](/guide/install) for turning
backups on). With that snapshot and the database backups, a cluster that is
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
- the first node's bootstrap flags (`--domain`, `--email`, `--version`);
- DNS access for the admin and app domains.

## Recovery

1. **A new first node** with the same flags as the lost cluster and
   `--restore latest`, which fetches the newest Nomad snapshot from the
   restic repository and loads it:

   ```sh
   curl -fsSL https://flotila.dev/bootstrap.sh |
     sudo env RESTIC_REPOSITORY=s3:... RESTIC_PASSWORD=... AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... \
     sh -s -- --domain admin.example.com --email ops@example.com --restore latest
   ```

   An older snapshot: `restic snapshots --tag nomad-snapshot`, then
   `restic dump <id> /alloc/data/nomad.snap > /root/nomad.snap` and
   `--restore /root/nomad.snap`.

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
   curl -H "Authorization: Bearer $T" $URL/api/dbs/$db | jq '.db | {kind, version, backup}' > spec.json
   curl -X PUT -H "Authorization: Bearer $T" $URL/api/dbs/$db -d @spec.json
   snap=$(curl -H "Authorization: Bearer $T" $URL/api/dbs/$db/backups | jq -r '.[0].id')
   # 409 until the database is healthy: retry
   curl -X POST -H "Authorization: Bearer $T" $URL/api/dbs/$db/restore -d "{\"snapshot\":\"$snap\"}"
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

## Practice it

`test/bootstrap/dr.sh` runs the whole drill on local containers: a cluster
with backups, an app with a secret and basic auth, a Postgres database with
rows; then every node is destroyed and a new cluster is built from the
backups, checks the data and joins another node. Results are in
`test/bootstrap/README.md`. Run the real thing on a spare machine now and
then: a backup you have never restored is a hope, not a backup.
