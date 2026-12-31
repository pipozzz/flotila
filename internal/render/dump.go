package render

import (
	"fmt"
	"slices"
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
//
// A masked dump (the database's masking rules, app/masking.go) loads the
// file into a throwaway database inside the same allocation (as a restore
// drill does: the database's image without a volume, reachable only from
// the allocation), runs the rules there and dumps that database instead.
// The unmasked file is moved out of /alloc/data before anything else and
// removed when the load is done; the hold task, which marks the dump ready,
// runs after the masking and refuses to without its marker.

// DumpKinds can be dumped to one file.
var DumpKinds = []string{"postgres", "mysql", "mariadb", "mongodb", "redis", "valkey", "libsql"}

// DumpJobID is the dump job of a database; its variable (EnvPath) holds
// the password.
func DumpJobID(dbID string) string { return "flotila-dump-" + dbID }

// DumpHoldSeconds is how long a finished dump stays downloadable.
const DumpHoldSeconds = 3600

// DumpReady is the file the hold task writes once the dump is complete.
const DumpReady = "/alloc/data/flotila-dump-ready"

// DumpFileOf is the file a kind's dump ends up as (plain SQL gzipped).
// (database: one inside the add-on).
func DumpFileOf(kind, database string) string {
	f := DumpFile[kind]
	if database != "" {
		f = InnerDumpFile(kind, database)
	}
	if strings.HasSuffix(f, ".sql") {
		f += ".gz"
	}
	return f
}

// DumpMasked is the file the mask task writes once the masked dump is
// complete; the hold task does nothing without it.
const DumpMasked = "/alloc/data/flotila-masked"

// DumpJob renders the job. snapshot "" dumps the running database;
// "latest" or a snapshot ID restores the file from its backups. masked
// runs d's masking rules on a throwaway copy and dumps that. database
// names one inside the add-on instead of its main one (never masked: the
// rules are the main one's).
func DumpJob(d *app.Database, dumpID, snapshot string, masked bool, database string) (*api.Job, error) {
	file, ok := DumpFile[d.Kind]
	if !ok || dumpDir[d.Kind] {
		return nil, fmt.Errorf("%s has no single-file dump", d.Kind)
	}
	if database != "" {
		if err := app.ValidInnerDB(d.Kind, d.Name, database); err != nil {
			return nil, err
		}
		if masked {
			return nil, fmt.Errorf("masking rules are for the main database, not %s", database)
		}
		file = InnerDumpFile(d.Kind, database)
	}
	id := DumpJobID(d.ID)
	var dump *api.Task
	if snapshot == "" {
		// The backup job's dump task, reading this job's variable.
		c := *d
		c.Backup = &app.DBBackup{Schedule: "0 3 * * *"}
		bj := dbBackupJob(&c, false)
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
		if database != "" {
			dump.SetConfig("args", batchScript("set -e; "+dumpOne(d.Kind, "DB", "PASSWORD", database, "/alloc/data/"+file)))
		}
	} else {
		which := snapshot
		if snapshot == "latest" {
			which = "--host flotila --tag " + shellQuote(d.ID) + " latest"
		}
		dump = api.NewTask("dump", "docker").
			SetConfig("image", resticImage).
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", batchScript("set -e; "+fetchDump(which, file))).
			SetLifecycle(&api.TaskLifecycle{Hook: "prestart"})
		dump.Templates = []*api.Template{{EmbeddedTmpl: ptr(repoCreds), DestPath: ptr("secrets/backup.env"), Envvars: ptr(true)}}
		dump.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	}
	out := "/alloc/data/" + file
	gz := ""
	if strings.HasSuffix(file, ".sql") {
		gz = fmt.Sprintf(`gzip -1 %s; `, out)
	}
	check := ""
	if masked {
		check = fmt.Sprintf(`[ -f %s ] || { echo "flotila: the dump was not masked" >&2; exit 1; }; `, DumpMasked)
	}
	hold := api.NewTask("hold", "docker").
		SetConfig("image", "busybox:1.37").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{fmt.Sprintf(`set -e; %s%sls -l /alloc/data; touch %s; sleep %d`, check, gz, DumpReady, DumpHoldSeconds)})
	hold.Resources = &api.Resources{CPU: ptr(50), MemoryMB: ptr(32)}

	job := api.NewBatchJob(id, id, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "dump", "flotila.app": d.ID, "flotila.dump": dumpID}
	tg := api.NewTaskGroup("dump", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
	tg.Tasks = []*api.Task{dump, hold}
	if masked {
		job.Meta["flotila.masked"] = "true"
		tasks, err := maskTasks(d, id)
		if err != nil {
			return nil, err
		}
		// dump (prestart) and the throwaway database (prestart sidecar),
		// then mask, then hold (poststop: after mask finished).
		hold.SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPoststop})
		tg.Tasks = append([]*api.Task{dump}, append(tasks, hold)...)
	}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job, nil
}

// maskTasks are the throwaway database and the task that loads the
// dump into it, masks it and dumps it again under the same file name.
func maskTasks(d *app.Database, jobID string) ([]*api.Task, error) {
	if !slices.Contains(app.MaskingKinds, d.Kind) {
		return nil, fmt.Errorf("masking is for %s, not %s", strings.Join(app.MaskingKinds, ", "), d.Kind)
	}
	if len(d.Masking) == 0 {
		return nil, fmt.Errorf("%s has no masking rules", d.ID)
	}
	var stmts []string
	for _, r := range d.Masking {
		q, err := app.MaskSQL(d.Kind, r)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, q)
	}
	file := DumpFile[d.Kind]
	out := "/alloc/data/" + file
	raw := "/alloc/tmp/unmasked-" + file

	db := dbTask(d, jobID)
	db.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: true})
	// The data lives in the task's directory and goes away with the
	// allocation; nothing serves it.
	db.SetConfig("volumes", []string{"local/data:" + app.Kinds[d.Kind].DataDir})

	var mask, redump string
	switch d.Kind {
	case "postgres":
		mask = fmt.Sprintf(`PGPASSWORD="$PASSWORD" psql -h "$DBHOST" -p "$DBPORT" -U %s -d %s -v ON_ERROR_STOP=1 -qAt -1 -c "$MASK"`, app.DBUser, d.Name)
		redump = fmt.Sprintf(`PGPASSWORD="$PASSWORD" pg_dump -h "$DBHOST" -p "$DBPORT" -U %s --no-owner -Fc %s -f %s.tmp`, app.DBUser, d.Name, out)
		stmts = []string{strings.Join(stmts, ";\n")}
	case "mysql", "mariadb":
		cli, dumper := "mysql", "mysqldump "+noGTID
		if d.Kind == "mariadb" {
			cli, dumper = "mariadb", "mariadb-dump"
		}
		mask = fmt.Sprintf(`MYSQL_PWD="$PASSWORD" %s -h "$DBHOST" -P "$DBPORT" -u %s --default-character-set=utf8mb4 %s -e "$MASK"`, cli, app.DBUser, d.Name)
		redump = fmt.Sprintf(`MYSQL_PWD="$PASSWORD" %s -h "$DBHOST" -P "$DBPORT" -u %s --single-transaction --no-tablespaces %s > %s.tmp`, dumper, app.DBUser, d.Name, out)
		stmts = []string{"SET FOREIGN_KEY_CHECKS=0;\nSTART TRANSACTION;\n" + strings.Join(stmts, ";\n") + ";\nCOMMIT;"}
	}
	load := strings.ReplaceAll(restoreScript(d), "/alloc/data/"+file, raw)
	script := fmt.Sprintf(`set -e
echo "flotila: masked dump of %[1]s"
RAW=%[2]s
trap 'rm -f "$RAW"' EXIT
mkdir -p /alloc/tmp
mv %[3]s "$RAW"
rm -rf /alloc/data/base
MASK=%[4]s
i=0; until %[5]s >/dev/null 2>&1; do i=$((i+1)); [ $i -lt 300 ] || { echo "flotila: the throwaway database did not start" >&2; exit 1; }; sleep 2; done
%[6]s
rm -f "$RAW"
echo "flotila: loaded; running %[7]d masking rules"
%[8]s
%[9]s
mv %[3]s.tmp %[3]s
touch %[10]s
echo "flotila: masked dump written"`,
		d.ID, raw, out, shellQuote(stmts[0]), drillReady[d.Kind], load, len(d.Masking), mask, redump, DumpMasked)
	t := api.NewTask("mask", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(script))).
		SetConfig("network_mode", "container:"+d.Kind+"-${NOMAD_ALLOC_ID}")
	t.Env = map[string]string{"DBHOST": "127.0.0.1", "DBPORT": fmt.Sprint(app.Kinds[d.Kind].Port)}
	t.Templates = []*api.Template{{EmbeddedTmpl: ptr(ownVar(jobID)), DestPath: ptr("secrets/db.env"), Envvars: ptr(true)}}
	burst(t, 500, 512)
	return []*api.Task{db, t}, nil
}
