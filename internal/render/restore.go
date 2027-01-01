package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// noGTID leaves the GTID state out of a mysqldump: a server with replicas
// has GTIDs on, and with them mysqldump --single-transaction needs the
// RELOAD privilege, which the app's user does not have, and its dump could
// not be loaded by that user.
const noGTID = "--set-gtid-purged=OFF"

// DumpFile is the file a database backup stores (under /alloc/data).
// ClickHouse, s3 and qdrant store a directory of files (dumpDir).
var DumpFile = map[string]string{"postgres": "dump.pgc", "mysql": "dump.sql", "mariadb": "dump.sql", "mongodb": "dump.archive", "libsql": "dump.libsql", "redis": "dump.rdb", "valkey": "dump.rdb", "clickhouse": "clickhouse", "s3": "s3", "rabbitmq": "definitions.json", "qdrant": "qdrant"}

// dumpDir: the kind's backup is a directory under /alloc/data.
var dumpDir = map[string]bool{"clickhouse": true, "s3": true, "qdrant": true}

// fetchBackup puts a database backup from the snapshot under /alloc/data.
func fetchBackup(snapshot, kind string) string {
	if dumpDir[kind] {
		// restic makes the target readable to root only; the tool's image
		// (curl's) runs as another user.
		return fmt.Sprintf(`restic restore %[1]s:/alloc/data/%[2]s --target /alloc/data/%[2]s && chmod -R a+rX /alloc/data/%[2]s && echo "fetched $(find /alloc/data/%[2]s -type f | wc -l) files"`, snapshot, DumpFile[kind])
	}
	fetch := fetchDump(snapshot, DumpFile[kind])
	if hasInner(kind) { // none in older snapshots
		fetch += fmt.Sprintf(` && restic restore %s:/alloc/data --target /alloc/data --include '/%s*'`, snapshot, innerPrefix)
	}
	return fetch
}

// toolImage is the image restoring (and drilling) a kind's backup, when it
// is not the database's own.
func toolImage(d *app.Database) string {
	switch d.Kind {
	case "libsql", "clickhouse", "rabbitmq", "qdrant":
		return curlImage
	case "s3":
		return rcloneImage
	}
	return d.Image()
}

// SnapshotsJobID lists the restic snapshots of one database/app.
func SnapshotsJobID(name string) string { return "flotila-snapshots-" + name }

// RestoreJobID restores a database; each restore is a new job version.
func RestoreJobID(name string) string { return "flotila-restore-" + name }

func oneShot(id string, meta map[string]string) (*api.Job, *api.TaskGroup) {
	job := api.NewBatchJob(id, id, "", 60)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = meta
	tg := api.NewTaskGroup("run", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job, tg
}

// ResticLocks goes before a script's restic commands. Each first removes
// stale locks (a run killed with its machine leaves one; restic calls a
// lock stale when it was not refreshed for 30 minutes), then waits for the
// others: a forget with --prune needs the repository for itself, while all
// databases back up into it, often at the same time.
const ResticLocks = `restic() { command restic unlock >/dev/null 2>&1 || true; command restic --retry-lock 10m "$@"; }; `

func resticTask(name, script string, tmpl string) *api.Task {
	t := api.NewTask(name, "docker").
		SetConfig("image", resticImage).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript("set -e; "+ResticLocks+script))
	t.Templates = []*api.Template{{EmbeddedTmpl: ptr(tmpl), DestPath: ptr("secrets/restic.env"), Envvars: ptr(true)}}
	t.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	return t
}

// SnapshotsJob prints `restic snapshots --json` for the tag on stdout (or
// for any of tags, if given). req makes every request a new job version,
// so it runs again.
func SnapshotsJob(name, req string, tags ...string) *api.Job {
	return snapshotsJob(SnapshotsJobID(name), name, req, "", tags)
}

// CopySnapshotsJobID lists a name's snapshots in the second repository;
// its own variable holds that repository's COPY_* keys.
func CopySnapshotsJobID(name string) string { return SnapshotsJobID(name) + "--copy" }

// CopySnapshotsJob is SnapshotsJob in the second repository.
func CopySnapshotsJob(name, req string, tags ...string) *api.Job {
	return snapshotsJob(CopySnapshotsJobID(name), name, req, CopyRepoEnv, tags)
}

func snapshotsJob(id, name, req, env string, tags []string) *api.Job {
	job, tg := oneShot(id, map[string]string{"flotila": "snapshots", "flotila.app": name, "flotila.req": req})
	if len(tags) == 0 {
		tags = []string{name}
	}
	tmpl := repoCreds
	if env != "" {
		tmpl += optVar(id)
	}
	tg.Tasks = []*api.Task{resticTask("restic",
		env+`restic snapshots --json --host flotila --tag `+strings.Join(tags, " --tag "), tmpl)}
	return job
}

// restoreJob is the common shape: a prestart "fetch" task (restic) and a
// "restore" task. Attempts are 0: a half-applied restore is never retried.
func restoreJob(name, restoreID, snapshot, fetchScript string, restore *api.Task) (*api.Job, *api.TaskGroup) {
	id := RestoreJobID(name)
	job, tg := oneShot(id, map[string]string{
		"flotila": "restore", "flotila.app": name,
		"flotila.restore": restoreID, "flotila.snapshot": snapshot,
	})
	// FLOTILA_REPO_COPY in the restore's variable: from the second repository.
	fetch := resticTask("fetch", `if [ -n "$FLOTILA_REPO_COPY" ]; then `+CopyRepoEnv+`fi; `+fetchScript, repoCreds+optVar(id))
	fetch.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
	tg.Tasks = []*api.Task{fetch, restore}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)} // room for the dump
	return job, tg
}

func fetchDump(snapshot, file string) string {
	return fmt.Sprintf(`restic dump %s /alloc/data/%s > /alloc/data/%[2]s.tmp && mv /alloc/data/%[2]s.tmp /alloc/data/%[2]s && ls -l /alloc/data/%[2]s`, snapshot, file)
}

func shTask(image, what, script string) *api.Task {
	t := api.NewTask("restore", "docker").
		SetConfig("image", image).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal("set -e; echo \"flotila: restoring "+what+"\"; "+script+"; echo 'flotila: restore finished'")))
	burst(t, 500, 512)
	return t
}

// redisRestore loads the RDB into a throwaway redis inside the restore job
// and makes the live database replicate from it once: a full sync swaps the
// dataset only after the whole RDB has arrived, so a failed restore leaves
// the data as it was, and redis never has to be stopped. Afterwards the
// database is a master again (and rewrites its AOF from the new data).
const redisRestore = `cd /alloc/data
redis-server --port 6379 --dir /alloc/data --dbfilename dump.rdb --appendonly no --save "" --requirepass "$PASSWORD" --daemonize yes --logfile /alloc/data/src.log
S="redis-cli -a $PASSWORD --no-auth-warning"
T="redis-cli -h $DBHOST -p $DBPORT -a $PASSWORD --no-auth-warning"
i=0; until [ "$($S ping 2>/dev/null)" = PONG ]; do i=$((i+1)); [ $i -gt 300 ] && { echo "backup did not load:"; tail -5 src.log; exit 1; }; sleep 1; done
echo "backup holds $($S dbsize) keys; database holds $($T dbsize) keys"
finish() { $T replicaof no one >/dev/null; $T config set masterauth "" >/dev/null; }
trap finish EXIT
$T config set masterauth "$PASSWORD" >/dev/null
$T replicaof "$NOMAD_HOST_IP_src" "$NOMAD_HOST_PORT_src" >/dev/null
i=0; until $T info replication | grep -q "master_link_status:up"; do i=$((i+1)); [ $i -gt 600 ] && { echo "sync did not finish; database left as it was"; exit 1; }; sleep 1; done
finish; trap - EXIT
echo "database now holds $($T dbsize) keys"`

// RestoreJob fetches the dump from a snapshot (prestart, restic) and loads
// it into the running database over the network. The snapshot may come from
// another database of the same kind (clone production into staging).
// mainOnly leaves out the databases inside the add-on: masking rules cover
// the main one, so a masked copy must not bring the others. preBackup
// stores what the database holds now before anything of it is replaced.
func RestoreJob(d *app.Database, restoreID, snapshot string, mainOnly, preBackup bool) *api.Job {
	script := restoreScript(d)
	restore := shTask(toolImage(d), snapshot+" into "+d.ID, script)
	restore.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(ownVar(RestoreJobID(d.ID)) + fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, backupService(d))),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	consulReader(restore)
	fetch := fetchBackup(snapshot, d.Kind)
	if mainOnly && hasInner(d.Kind) {
		fetch = fetchDump(snapshot, DumpFile[d.Kind])
	}
	if preBackup {
		fetch = preRestoreBackup(d.ID) + fetch
	}
	job, tg := restoreJob(d.ID, restoreID, snapshot, fetch, restore)
	if preBackup {
		tg.Tasks = append(tg.Tasks, preDumpTask(d))
		burst(tg.Tasks[0], 200, 512) // it also backs up, like a backup job's restic
		tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(4096)}
	}
	if app.RedisLike(d.Kind) {
		// The database connects back to the throwaway redis on this port.
		tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "src", To: 6379}}}}
		restore.SetConfig("ports", []string{"src"})
	}
	return job
}

// preDumpTask dumps the live database like its scheduled backup does, next
// to the fetch task, which waits for it (preRestoreBackup).
func preDumpTask(d *app.Database) *api.Task {
	c := *d
	c.Backup = &app.DBBackup{} // no point-in-time base backup, no copy
	c.Replicas = 0             // what is about to be replaced: the primary's data
	t := dbBackupJob(&c, true).TaskGroups[0].Tasks[0]
	t.Name = "predump"
	script := t.Config["args"].([]string)[0]
	t.SetConfig("args", []string{strings.Replace(script, "\nc=$?;", "\n"+`c=$?; if [ $c = 0 ]; then : > /alloc/data/predumped; else echo "flotila: the backup before the restore failed; nothing was changed" >&2; fi;`, 1)})
	// The password is in the restore's variable, whatever the database's
	// backup job has.
	for _, tpl := range t.Templates {
		tpl.EmbeddedTmpl = ptr(strings.ReplaceAll(*tpl.EmbeddedTmpl, "nomad/jobs/"+BackupJobID(d.ID)+`"`, "nomad/jobs/"+RestoreJobID(d.ID)+`"`))
	}
	return t
}

// preRestoreBackup runs at the start of the fetch task: the live dump goes
// into the repository, then makes room for the fetched one.
func preRestoreBackup(id string) string {
	return fmt.Sprintf(`set -e
echo "flotila: backing up the current data first"
until [ -e /alloc/data/predumped ]; do sleep 1; done
rm /alloc/data/predumped
restic backup --host flotila --tag %[1]s /alloc/data || { echo "flotila: the backup before the restore failed; nothing was changed" >&2; exit 1; }
restic forget --host flotila --tag %[1]s --keep-last 10 || true
find /alloc/data -mindepth 1 -delete
echo "flotila: the current data is stored (tag %[1]s)"
`, PreRestoreTag(id))
}

// redisBins names a RedisLike kind's own binaries in a script written
// with redis-cli and redis-server.
func redisBins(kind, script string) string {
	script = strings.ReplaceAll(script, "redis-cli", app.RedisCLI(kind))
	return strings.ReplaceAll(script, "redis-server", app.RedisServer(kind))
}

// backupService is the Consul service backups and restores talk to: the
// database's, or RabbitMQ's management API.
func backupService(d *app.Database) string {
	if d.Kind == "rabbitmq" {
		return app.ManagementService(d.ID)
	}
	return d.ID
}

// timescaleRestore wraps a pg_restore into a TimescaleDB database in
// timescaledb_pre_restore() and timescaledb_post_restore() (hypertables
// and their chunks restore only so); post runs whatever the restore did.
func timescaleRestore(d *app.Database, psql, restore string) string {
	if !d.HasExtension("timescaledb") {
		return restore
	}
	return fmt.Sprintf(`%[1]s -v ON_ERROR_STOP=1 -qtAc 'CREATE EXTENSION IF NOT EXISTS timescaledb' -c 'SELECT timescaledb_pre_restore()' >/dev/null
rc=0
%[2]s || rc=$?
%[1]s -v ON_ERROR_STOP=1 -qtAc 'SELECT timescaledb_post_restore()' >/dev/null
[ "$rc" = 0 ] || exit "$rc"`, psql, restore)
}

// restoreScript loads /alloc/data/<DumpFile> into the database at
// $DBHOST:$DBPORT (password in $PASSWORD).
func restoreScript(d *app.Database) string {
	file := DumpFile[d.Kind]
	var script string
	switch d.Kind {
	case "postgres":
		script = pgRestoreFn + pgRestore(d, "DB", "PASSWORD", d.Name, "/alloc/data/"+file) + loadInner(d, "DB", "PASSWORD")
	case "mysql", "mariadb":
		// mysqldump output drops and re-creates each table.
		cli, _ := myTools(d.Kind)
		script = sqlClient(cli, "DB", "PASSWORD", app.DBUser) + " " + d.Name + " < /alloc/data/" + file + loadInner(d, "DB", "PASSWORD")
	case "libsql":
		script = "DUMP=/alloc/data/" + file + "\n" + strings.TrimSpace(libsqlRestore)
	case "mongodb":
		// --drop replaces each collection in the dump; the namespaces are
		// mapped to this database, so a clone from another one lands here.
		script = mongoAuth + fmt.Sprintf(`mongorestore "$@" --host "$DBHOST" --port "$DBPORT" --drop --nsInclude='*' --nsFrom='$db$.$coll$' --nsTo='%s.$coll$' --archive=/alloc/data/%s`, d.Name, file)
	case "redis", "valkey":
		script = redisBins(d.Kind, redisRestore)
	case "clickhouse":
		script = "DB=" + app.EngineDB(d.Kind, d.Name) + "\n" + strings.TrimSpace(clickhouseRestore)
	case "rabbitmq":
		// The import adds and updates what the file defines (into this
		// service's vhost, also from another service's backup); what was
		// declared since stays.
		script = rabbitVhost(d) + `curl -fsS -u "` + app.DBUser + `:$PASSWORD" -H 'content-type: application/json' --data-binary @/alloc/data/` + file + ` "http://$DBHOST:$DBPORT/api/definitions/$VHOST"
echo "vhost $VHOST holds $(curl -fsS -u "` + app.DBUser + `:$PASSWORD" "http://$DBHOST:$DBPORT/api/queues/$VHOST?columns=name" | grep -o '"name"' | wc -l) queues"`
	case "qdrant":
		script = strings.TrimSpace(qdrantRestore)
	case "s3":
		// sync: the bucket ends up as in the backup (objects added since
		// are deleted).
		script = "BUCKET=" + shellQuote(d.Name) + "\n" + rcloneEnv + `rclone sync /alloc/data/s3 "s3:$BUCKET"
echo "bucket $BUCKET holds $(rclone size "s3:$BUCKET" --json)"`
	}
	return script
}

// AppRestoreJob restores an app's own backup: a postgres dump back into the
// DSN it was taken from, or a host path on the node it was taken on.
func AppRestoreJob(a *app.App, restoreID, snapshot, node string) *api.Job {
	id := RestoreJobID(a.ID)
	switch a.Backup.Kind {
	case "volume":
		// restic writes straight into the host path; --delete removes files
		// that are not in the backup, so the path matches the snapshot.
		fetch := fmt.Sprintf(`restic restore %s:/data --target /data --delete`, snapshot)
		done := shTask(resticImage, snapshot+" into "+a.Backup.Source, "ls -la /data | head -20")
		done.Resources = &api.Resources{CPU: ptr(100), MemoryMB: ptr(64)}
		job, tg := restoreJob(a.ID, restoreID, snapshot, fetch, done)
		for _, t := range tg.Tasks {
			t.SetConfig("volumes", []string{a.Backup.Source + ":/data"})
		}
		tg.Tasks[0].Resources.MemoryMB = ptr(512)
		job.Constraints = []*api.Constraint{{LTarget: "${node.unique.name}", Operand: "=", RTarget: node}}
		return job
	default: // postgres
		restore := shTask("postgres:17-alpine", snapshot+" into the backup source database",
			`pg_restore -d "$SOURCE" --clean --if-exists --no-owner --single-transaction --exit-on-error /alloc/data/dump.pgc`)
		restore.Templates = []*api.Template{{EmbeddedTmpl: ptr(ownVar(id)), DestPath: ptr("secrets/db.env"), Envvars: ptr(true)}}
		job, _ := restoreJob(a.ID, restoreID, snapshot, fetchDump(snapshot, "dump.pgc"), restore)
		return job
	}
}
