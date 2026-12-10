# Upgrading

Run the control-plane job with the new image (`nomad job run -var image=… deploy/jobs/flotila.nomad.hcl`,
or `deploy/install.sh` again). Replicas are replaced one at a time. The
first new replica migrates the stored data if its format changed, after
backing it up under `flotila/backup/`. Apps, databases and the edge are not
touched; the API keeps answering reads all along, and writes on replicas
that do not match the data answer 503 with `Retry-After` for the moments
in between.

`GET /api/system` shows the build version, the data schema it knows, the
stored one, the migration history and (admins) the backups. To go back to
an older release, deploy it (its replicas start read-only on newer data),
then restore the backup taken before the upgrade:

```sh
curl -X POST -H "Authorization: Bearer $FLOTILA_TOKEN" \
  https://admin.example.com/api/system/restore -d '{"backup":"20261210T084948-v2"}'
```

Only a release of the backup's schema version can restore it; changes made
after the upgrade are lost, records created after it are kept.
