package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Point-in-time recovery (postgres). Three pieces, all reaching the database
// over the network like the dump does:
//
//   - WALJob streams the WAL with pg_receivewal (a replication slot keeps
//     what it has not received yet) and ships the directory with restic
//     every minute; the latest WAL snapshot always holds the WAL of the
//     whole retention window (restic stores each segment once).
//   - DBBackupJob also takes a base backup (pg_basebackup) when PITR is on.
//   - PITRJob fills a new database's volume from a base backup and the WAL,
//     with a recovery target; Postgres replays up to it and promotes.

// WALSlot is the replication slot the WAL stream uses.
const WALSlot = "flotila_wal"

// WALJobID streams one database's WAL.
func WALJobID(dbID string) string { return "flotila-wal-" + dbID }

// PITRJobID fills a new database's volume (namespace default: the volume's).
func PITRJobID(dbID string) string { return "flotila-pitr-" + dbID }

// BaseTag and WALTag are the restic tags of a database's base backups and
// WAL snapshots (its dumps are tagged with the ID alone).
func BaseTag(dbID string) string { return dbID + ".base" }
func WALTag(dbID string) string  { return dbID + ".wal" }

// walDir is the shipped directory in the WAL job. The receiver writes into
// cur/; after a gap (the slot lost WAL it had not received) cur/ moves
// aside as gap-<time>/ and a new cur/ starts, so earlier WAL stays shipped.
const walDir = "/alloc/data/wal"

// HeartbeatSeconds: the WAL job commits a tiny transaction this often, so a
// recovery target is always followed by a commit in the archived WAL
// (otherwise recovery would end before reaching it, which Postgres refuses).
const HeartbeatSeconds = 30

// pgEnv connects psql and the pg_* tools to the database (DBHOST/DBPORT
// from Consul, PASSWORD from the job's own variable).
const pgEnv = `export PGHOST="$DBHOST" PGPORT="$DBPORT" PGUSER=` + app.DBUser + ` PGPASSWORD="$PASSWORD"
`

func dbAddr(id string) string {
	return fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, id)
}

// WALJob renders the WAL stream of a database (system namespace; PASSWORD
// in its own variable). The alloc dir is sticky: a restart keeps the WAL it
// has, and a new alloc first fetches the latest WAL snapshot.
func WALJob(d *app.Database) *api.Job {
	id := WALJobID(d.ID)
	job := api.NewServiceJob(id, id, "", 40)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "wal", "flotila.app": d.ID}
	tg := api.NewTaskGroup("wal", 1)
	tg.EphemeralDisk = &api.EphemeralDisk{Sticky: ptr(true), Migrate: ptr(true), SizeMB: ptr(1024)}
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(10), Interval: ptr(30 * time.Minute), Delay: ptr(15 * time.Second), Mode: ptr("delay")}
	tmpl := func(extra string) []*api.Template {
		return []*api.Template{{EmbeddedTmpl: ptr(repoCreds + ownVar(id) + extra), DestPath: ptr("secrets/wal.env"), Envvars: ptr(true)}}
	}
	tag := WALTag(d.ID)

	seed := resticTask("seed", literal(fmt.Sprintf(`mkdir -p %[1]s
if [ -z "$(ls -A %[1]s)" ] && restic cat config >/dev/null 2>&1 && restic snapshots --host flotila --tag %[2]s --latest 1 | grep -q %[2]s; then
  echo "flotila: fetching the latest WAL snapshot"
  restic restore latest:%[1]s --host flotila --tag %[2]s --target %[1]s
fi
ls %[1]s`, walDir, tag)), "")
	seed.Templates = tmpl("")
	seed.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})

	receive := api.NewTask("receive", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{literal(pgEnv + fmt.Sprintf(`W=%[1]s/cur; mkdir -p "$W"
( while sleep %[3]d; do psql -d postgres -qAtc 'SELECT txid_current()' >/dev/null 2>&1; done ) &
while :; do
  if ! pg_receivewal --slot %[2]s --create-slot --if-not-exists 2>/tmp/err; then cat /tmp/err >&2; sleep 10; continue; fi
  echo "flotila: streaming WAL into $W"
  pg_receivewal -D "$W" --slot %[2]s -n 2>/tmp/err || true
  cat /tmp/err >&2
  if grep -qE 'has already been removed|invalidated' /tmp/err; then
    echo "flotila: WAL gap (the slot lost WAL that was not received yet); restores across it fail until the next base backup"
    mv "$W" %[1]s/gap-$(date +%%s); mkdir -p "$W"
    psql -d postgres -qc "SELECT pg_drop_replication_slot('%[2]s') FROM pg_replication_slots WHERE slot_name = '%[2]s' AND NOT active" || true
  fi
  sleep 5
done`, walDir, WALSlot, HeartbeatSeconds))})
	receive.Templates = tmpl(dbAddr(d.ID))
	consulReader(receive)
	receive.Resources = &api.Resources{CPU: ptr(100), MemoryMB: ptr(128)}

	// WAL older than the retention (plus a day: the oldest base backup
	// needs the WAL after it) is dropped here; restic keeps the last
	// snapshots, the backup job's prune frees the rest.
	keepMin := (d.Backup.KeepDaily + 1) * 24 * 60
	ship := resticTask("ship", literal(fmt.Sprintf(`restic cat config >/dev/null 2>&1 || restic init || true
n=0
while :; do
  find %[1]s -type f ! -name '*.history' ! -name '*.partial' -mmin +%[3]d -delete
  find %[1]s -mindepth 1 -type d -empty ! -name cur -delete
  if [ -n "$(ls -A %[1]s/cur 2>/dev/null)" ]; then
    restic backup --retry-lock 5m --host flotila --tag %[2]s --skip-if-unchanged -q %[1]s || echo "flotila: WAL upload failed; retrying in a minute"
    if [ $((n %% 60)) -eq 0 ]; then restic forget --retry-lock 5m --host flotila --tag %[2]s --keep-last 5 -q || true; fi
    n=$((n+1))
  fi
  sleep 60
done`, walDir, tag, keepMin)), "")
	ship.Templates = tmpl("")
	ship.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}

	tg.Tasks = []*api.Task{seed, receive, ship}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// baseBackup is the dump task's extra step with PITR: a plain tar base
// backup (restic compresses it, and unchanged pages deduplicate day to day).
const baseBackup = `rm -rf /alloc/data/base
PGPASSWORD="$PASSWORD" pg_basebackup -h "$DBHOST" -p "$DBPORT" -U ` + app.DBUser + ` -D /alloc/data/base -Ft -X stream -c fast
ls -l /alloc/data/base`

// PITRJob restores src's base backup and WAL into d's (new, empty) volume
// and leaves recovery settings for Postgres: on its first start it replays
// the WAL up to the target and promotes. The job runs in the volume's
// namespace; its own variable holds a copy of the repository credentials
// while it runs.
func PITRJob(d *app.Database) *api.Job {
	o := d.Origin
	id := PITRJobID(d.ID)
	job, tg := oneShot(id, map[string]string{"flotila": "pitr", "flotila.app": d.ID, "flotila.restore": o.RestoreID, "flotila.snapshot": o.Base})
	job.Namespace = ptr("default")
	tg.Volumes = map[string]*api.VolumeRequest{"data": {
		Name: "data", Type: "host", Source: d.VolumeName(),
		AccessMode: "single-node-single-writer", AttachmentMode: "file-system",
	}}
	target := "the end of the archived WAL"
	if !o.Time.IsZero() {
		target = o.Time.UTC().Format(time.RFC3339)
	}
	data := app.Kinds["postgres"].DataDir
	t := resticTask("restore", literal("set -o pipefail\n"+fmt.Sprintf(`V=/pgdata; W=$V/flotila-wal
echo "flotila: restoring %[1]s (base backup %[2]s, WAL up to %[3]s) into %[4]s"
find "$V" -mindepth 1 -delete
restic dump %[2]s /alloc/data/base/base.tar | tar -xf - -C "$V"
mkdir -p "$V/pg_wal" && restic dump %[2]s /alloc/data/base/pg_wal.tar | tar -xf - -C "$V/pg_wal"
mkdir -p "$W"
if restic snapshots --host flotila --tag %[5]s --latest 1 | grep -q %[5]s; then
  restic restore latest:%[6]s --host flotila --tag %[5]s --target "$W/in"
  find "$W/in" -type f -exec mv -f {} "$W/" \;
  rm -rf "$W/in"
fi
for f in "$W"/*.partial; do [ -e "$f" ] || continue; [ -e "${f%%.partial}" ] && rm -f "$f" || mv "$f" "${f%%.partial}"; done
rm -f "$V/postmaster.pid" "$V/standby.signal"; rm -rf "$V"/pg_replslot/*
touch "$V/recovery.signal"
cat >> "$V/postgresql.auto.conf" <<'EOF'
%[7]sEOF
echo "flotila: $(ls "$W" | wc -l) WAL files, $(du -sh "$V" | cut -f1) restored; Postgres replays to %[3]s on its first start"`,
		o.DB, o.Base, target, d.ID, WALTag(o.DB), walDir, recoveryConf(data, o.Time))), ownVar(id))
	t.VolumeMounts = []*api.VolumeMount{{Volume: ptr("data"), Destination: ptr("/pgdata")}}
	t.Resources = &api.Resources{CPU: ptr(500), MemoryMB: ptr(512)}
	tg.Tasks = []*api.Task{t}
	return job
}

// recoveryConf is appended to postgresql.auto.conf; the setup task resets
// it once Postgres has promoted.
func recoveryConf(dataDir string, target time.Time) string {
	s := fmt.Sprintf("restore_command = 'cp %s/flotila-wal/%%f \"%%p\"'\nrecovery_target_timeline = 'latest'\nrecovery_target_action = 'promote'\n", dataDir)
	if !target.IsZero() {
		s += fmt.Sprintf("recovery_target_time = '%s'\n", target.UTC().Format("2006-01-02 15:04:05.999999+00"))
	}
	return s
}

// pgSetupPITR is the setup task's part for WAL streaming: a replication
// line in pg_hba.conf (the same method as the image's line for everyone)
// and a cap on what the slot may hold back when the stream stops.
func pgSetupPITR(dataDir string) string {
	return fmt.Sprintf(`H=%[1]s/pg_hba.conf
if ! grep -q '^host replication %[2]s all' "$H"; then
  m=$(awk '$1=="host" && $2=="all" && $3=="all" && $4=="all" {print $5; exit}' "$H")
  printf '\nhost replication %[2]s all %%s\n' "${m:-scram-sha-256}" >> "$H"
  echo "flotila: replication allowed for the WAL stream"
fi
psql -qc "ALTER SYSTEM SET max_slot_wal_keep_size = '1GB'" -c 'SELECT pg_reload_conf()' >/dev/null
`, dataDir, app.DBUser)
}

// pgSetupOrigin finishes a point-in-time restore once Postgres promoted:
// drops the recovery settings and the copied WAL, gives the app user this
// database's password and renames the source's database to this one.
func pgSetupOrigin(d *app.Database, dataDir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `i=0; until [ "$(psql -tAc 'SELECT pg_is_in_recovery()')" = f ]; do i=$((i+1)); [ $i -lt 3600 ] || { echo "still in recovery"; exit 1; }; sleep 2; done
if [ -d %[1]s/flotila-wal ]; then
  psql -v ON_ERROR_STOP=1 -q -c 'ALTER SYSTEM RESET restore_command' -c 'ALTER SYSTEM RESET recovery_target_time' -c 'ALTER SYSTEM RESET recovery_target_action' -c 'ALTER SYSTEM RESET recovery_target_timeline' -c 'SELECT pg_reload_conf()' >/dev/null
  rm -rf %[1]s/flotila-wal
  echo "flotila: point-in-time restore finished"
fi
printf "ALTER ROLE %[2]s PASSWORD :'pw';\n" | psql -v ON_ERROR_STOP=1 -q -v pw="$POSTGRES_PASSWORD"
`, dataDir, app.DBUser)
	if d.Origin.Name != d.Name {
		fmt.Fprintf(&b, `if [ "$(psql -tAc "SELECT count(*) FROM pg_database WHERE datname = '%[2]s'")" = 0 ]; then
  psql -v ON_ERROR_STOP=1 -qc 'ALTER DATABASE %[1]s RENAME TO %[3]s'
  echo "flotila: database %[1]s renamed to %[3]s"
fi
`, pgIdent(d.Origin.Name), d.Name, pgIdent(d.Name))
	}
	return b.String()
}
