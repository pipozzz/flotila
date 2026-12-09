package render

import (
	"fmt"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// DumpFile is the file a database backup stores (under /alloc/data).
var DumpFile = map[string]string{"postgres": "dump.pgc", "mysql": "dump.sql", "redis": "dump.rdb"}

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

func resticTask(name, script string, tmpl string) *api.Task {
	t := api.NewTask(name, "docker").
		SetConfig("image", resticImage).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{"set -e; " + script})
	t.Templates = []*api.Template{{EmbeddedTmpl: ptr(tmpl), DestPath: ptr("secrets/restic.env"), Envvars: ptr(true)}}
	t.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	return t
}

// SnapshotsJob prints `restic snapshots --json` for the tag on stdout.
// req makes every request a new job version, so it runs again.
func SnapshotsJob(name, req string) *api.Job {
	job, tg := oneShot(SnapshotsJobID(name), map[string]string{"flotila": "snapshots", "flotila.app": name, "flotila.req": req})
	tg.Tasks = []*api.Task{resticTask("restic",
		fmt.Sprintf(`restic snapshots --json --host flotila --tag %s`, name), repoCreds)}
	return job
}

// RestoreJob fetches the dump from a snapshot (prestart, restic) and loads
// it into the running database over the network. The snapshot may come from
// another database of the same kind (clone production into staging).
func RestoreJob(d *app.Database, restoreID, snapshot string) *api.Job {
	id := RestoreJobID(d.Name)
	job, tg := oneShot(id, map[string]string{
		"flotila": "restore", "flotila.app": d.Name,
		"flotila.restore": restoreID, "flotila.snapshot": snapshot,
	})
	file := DumpFile[d.Kind]
	fetch := resticTask("fetch",
		fmt.Sprintf(`restic dump %s /alloc/data/%s > /alloc/data/%[2]s.tmp && mv /alloc/data/%[2]s.tmp /alloc/data/%[2]s && ls -l /alloc/data/%[2]s`, snapshot, file),
		repoCreds)
	fetch.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})

	var script string
	switch d.Kind {
	case "postgres":
		// --clean drops the objects in the dump first; one transaction, so a
		// failed restore leaves the database as it was.
		script = fmt.Sprintf(`PGPASSWORD="$PASSWORD" pg_restore -h "$DBHOST" -p "$DBPORT" -U %s -d %s --clean --if-exists --no-owner --single-transaction --exit-on-error /alloc/data/%s`, app.DBUser, d.Name, file)
	case "mysql":
		// mysqldump output drops and re-creates each table.
		script = fmt.Sprintf(`MYSQL_PWD="$PASSWORD" mysql -h "$DBHOST" -P "$DBPORT" -u %s %s < /alloc/data/%s`, app.DBUser, d.Name, file)
	}
	restore := api.NewTask("restore", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{"set -e; echo \"flotila: restoring " + snapshot + " into " + d.Name + "\"; " + script + "; echo 'flotila: restore finished'"})
	restore.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(ownVar(id) + fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, d.Name)),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	restore.Resources = &api.Resources{CPU: ptr(500), MemoryMB: ptr(512)}
	tg.Tasks = []*api.Task{fetch, restore}
	// Room for the dump file (attempts are 0: a half-applied restore is never retried).
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
	return job
}
