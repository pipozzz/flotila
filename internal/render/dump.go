package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Dumps for download: a one-off job per database that writes a portable
// dump into its allocation directory, from the running database (the
// backup job's dump task) or from a backup (restic dump), compresses
// plain SQL, and keeps the allocation alive for an hour so the control
// plane can stream the file (DumpHold). Only one dump per database runs
// at a time.

// DumpKinds can be dumped to one file.
var DumpKinds = []string{"postgres", "mysql", "mariadb", "mongodb", "redis", "libsql"}

// DumpJobID is the dump job of a database; its variable (EnvPath) holds
// the password.
func DumpJobID(dbID string) string { return "flotila-dump-" + dbID }

// DumpHoldSeconds is how long a finished dump stays downloadable.
const DumpHoldSeconds = 3600

// DumpReady is the file the hold task writes once the dump is complete.
const DumpReady = "/alloc/data/flotila-dump-ready"

// DumpFileOf is the file a kind's dump ends up as (plain SQL gzipped).
func DumpFileOf(kind string) string {
	f := DumpFile[kind]
	if strings.HasSuffix(f, ".sql") {
		f += ".gz"
	}
	return f
}

// DumpJob renders the job. snapshot "" dumps the running database;
// "latest" or a snapshot ID restores the file from its backups.
func DumpJob(d *app.Database, dumpID, snapshot string) (*api.Job, error) {
	file, ok := DumpFile[d.Kind]
	if !ok || dumpDir[d.Kind] {
		return nil, fmt.Errorf("%s has no single-file dump", d.Kind)
	}
	id := DumpJobID(d.ID)
	var dump *api.Task
	if snapshot == "" {
		// The backup job's dump task, reading this job's variable.
		c := *d
		c.Backup = &app.DBBackup{Schedule: "0 3 * * *"}
		bj := DBBackupJob(&c)
		for _, t := range bj.TaskGroups[0].Tasks {
			if t.Name == "dump" {
				dump = t
			}
		}
		if dump == nil {
			return nil, fmt.Errorf("%s: no dump task", d.Kind)
		}
		for _, tm := range dump.Templates {
			s := strings.ReplaceAll(*tm.EmbeddedTmpl, `"nomad/jobs/`+BackupJobID(d.ID)+`"`, `"nomad/jobs/`+id+`"`)
			tm.EmbeddedTmpl = &s
		}
	} else {
		which := snapshot
		if snapshot == "latest" {
			which = "--host flotila --tag " + shellQuote(d.ID) + " latest"
		}
		dump = api.NewTask("dump", "docker").
			SetConfig("image", resticImage).
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", []string{"set -e; " + fetchDump(which, file)}).
			SetLifecycle(&api.TaskLifecycle{Hook: "prestart"})
		dump.Templates = []*api.Template{{EmbeddedTmpl: ptr(repoCreds), DestPath: ptr("secrets/backup.env"), Envvars: ptr(true)}}
		dump.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	}
	out := "/alloc/data/" + file
	gz := ""
	if strings.HasSuffix(file, ".sql") {
		gz = fmt.Sprintf(`gzip -1 %s; `, out)
	}
	hold := api.NewTask("hold", "docker").
		SetConfig("image", "busybox:1.37").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{fmt.Sprintf(`set -e; %sls -l /alloc/data; touch %s; sleep %d`, gz, DumpReady, DumpHoldSeconds)})
	hold.Resources = &api.Resources{CPU: ptr(50), MemoryMB: ptr(32)}

	job := api.NewBatchJob(id, id, "", 40)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "dump", "flotila.app": d.ID, "flotila.dump": dumpID}
	tg := api.NewTaskGroup("dump", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
	tg.Tasks = []*api.Task{dump, hold}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job, nil
}
