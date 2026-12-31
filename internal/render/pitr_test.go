package render

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func pitrDB() *app.Database {
	d := &app.Database{ID: "shop--production--main", Project: "shop", Environment: "production", Name: "main", Kind: "postgres",
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, PITR: true}}
	d.Defaults()
	return d
}

func taskNamed(t *testing.T, tasks []*api.Task, name string) *api.Task {
	t.Helper()
	for _, tk := range tasks {
		if tk.Name == name {
			return tk
		}
	}
	t.Fatalf("no task %s", name)
	return nil
}

func TestWALJob(t *testing.T) {
	j := WALJob(pitrDB())
	if *j.ID != "flotila-wal-shop--production--main" || *j.Namespace != SystemNamespace || *j.Type != "service" {
		t.Fatalf("job: %s %s %s", *j.ID, *j.Namespace, *j.Type)
	}
	tg := j.TaskGroups[0]
	if !*tg.EphemeralDisk.Sticky || !*tg.EphemeralDisk.Migrate {
		t.Fatal("the WAL directory must survive restarts")
	}
	recv := taskNamed(t, tg.Tasks, "receive")
	args := recv.Config["args"].([]string)[0]
	for _, want := range []string{"--slot flotila_wal --create-slot --if-not-exists", `-D "$W" --slot flotila_wal -n`, "SELECT txid_current()", "gap-$(date +%s)"} {
		if !strings.Contains(args, want) {
			t.Errorf("receive script lacks %q", want)
		}
	}
	if recv.Config["image"] != "postgres:17-alpine" || recv.Consul == nil {
		t.Errorf("receive: image %v, consul %v", recv.Config["image"], recv.Consul)
	}
	ship := taskNamed(t, tg.Tasks, "ship").Config["args"].([]string)[0]
	if !strings.Contains(ship, "--tag shop--production--main.wal --skip-if-unchanged") || !strings.Contains(ship, "-mmin +11520") {
		t.Errorf("ship: %s", ship)
	}
	if taskNamed(t, tg.Tasks, "seed").Lifecycle.Hook != "prestart" {
		t.Error("seed must run before the stream")
	}
}

func TestPITRBackupAndSetup(t *testing.T) {
	d := pitrDB()
	b := DBBackupJob(d).TaskGroups[0].Tasks
	if dump := b[0].Config["args"].([]string)[0]; !strings.Contains(dump, "pg_basebackup") || !strings.Contains(dump, "-Ft -X stream") {
		t.Errorf("dump: %s", dump)
	}
	if r := b[1].Config["args"].([]string)[0]; !strings.Contains(r, "--tag shop--production--main.base /alloc/data/base") ||
		!strings.Contains(r, `$NODE" /alloc/data --exclude /alloc/data/base`) || !strings.Contains(r, "--keep-daily 7 --group-by host --keep-tag flotila-pinned --prune\n") {
		t.Errorf("restic: %s", r)
	}
	setup := taskNamed(t, DBJob(d).TaskGroups[0].Tasks, "setup")
	args := setup.Config["args"].([]string)[0]
	if !strings.Contains(args, "host replication app all") || !strings.Contains(args, "max_slot_wal_keep_size = '1GB'") || strings.Contains(args, "RENAME") {
		t.Errorf("setup: %s", args)
	}
	if len(setup.VolumeMounts) != 1 {
		t.Error("setup edits pg_hba.conf on the volume")
	}
	// Without PITR or extensions there is no setup task (no job change).
	d.Backup.PITR = false
	if n := len(DBJob(d).TaskGroups[0].Tasks); n != 1 {
		t.Errorf("tasks without pitr: %d", n)
	}
}

func TestPITRJob(t *testing.T) {
	d := pitrDB()
	d.ID, d.Name, d.Backup = "shop--production--main-t", "main-t", nil
	at := time.Date(2026, 12, 13, 9, 41, 5, 250e6, time.UTC)
	d.Origin = &app.DBOrigin{DB: "shop--production--main", Name: "main", Time: at, Base: "3d569afd", RestoreID: "r1", Status: "restoring"}
	j := PITRJob(d)
	if *j.ID != "flotila-pitr-shop--production--main-t" || *j.Namespace != "default" || j.TaskGroups[0].Volumes["data"].Source != "shop--production--main-t-data" {
		t.Fatalf("job: %s %s", *j.ID, *j.Namespace)
	}
	args := j.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	for _, want := range []string{
		`restic dump 3d569afd /alloc/data/base/base.tar | tar -xf - -C "$V"`,
		"--tag shop--production--main.wal",
		"recovery_target_time = '2026-12-13 09:41:05.25+00'",
		`restore_command = 'cp /var/lib/postgresql/data/flotila-wal/%f "%p"'`,
		"recovery_target_action = 'promote'",
		"$${f%.partial}", // shell expansion, escaped from Nomad
	} {
		if !strings.Contains(args, want) {
			t.Errorf("restore script lacks %q", want)
		}
	}
	setup := taskNamed(t, DBJob(d).TaskGroups[0].Tasks, "setup").Config["args"].([]string)[0]
	for _, want := range []string{"pg_is_in_recovery", "ALTER SYSTEM RESET restore_command", `ALTER DATABASE "main" RENAME TO "main-t"`, "ALTER ROLE app PASSWORD :'pw'"} {
		if !strings.Contains(setup, want) {
			t.Errorf("setup lacks %q", want)
		}
	}
	// The latest state: no target time.
	d.Origin.Time = time.Time{}
	if strings.Contains(PITRJob(d).TaskGroups[0].Tasks[0].Config["args"].([]string)[0], "recovery_target_time =") {
		t.Error("no target: recover to the end of the WAL")
	}
}
