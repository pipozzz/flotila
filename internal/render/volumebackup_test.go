package render

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func volumeApp() *app.App {
	a := &app.App{ID: "shop--prod--cms", Project: "shop", Environment: "prod", Name: "cms", Image: "ghost:5",
		Services: []app.Service{
			{Name: "web", Port: 2368, Count: 1, Volumes: []app.Volume{{Name: "content", Path: "/var/lib/ghost/content"}}},
			{Name: "worker", Count: 1, Volumes: []app.Volume{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}}},
			{Name: "cron", Count: 2},
		},
		Backup: &app.Backup{Kind: app.BackupVolumes, Schedule: "0 3 * * *"}}
	a.Defaults()
	return a
}

func TestVolumeBackupJob(t *testing.T) {
	a := volumeApp()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	job := VolumeBackupJob(a, []VolumeLoc{
		{Service: "worker", Volume: "a", NodeID: "n2", HostPath: "/opt/v/a1"},
		{Service: "web", Volume: "content", NodeID: "n1", HostPath: "/opt/v/c1"},
		{Service: "worker", Volume: "b", NodeID: "n2", HostPath: "/opt/v/b1"},
	})
	if *job.ID != BackupJobID(a.ID) || job.Periodic == nil || *job.Periodic.Spec != "0 3 * * *" || len(job.TaskGroups) != 2 {
		t.Fatalf("job %+v", job)
	}
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	if *web.Name != "web" || web.Constraints[0].RTarget != "n1" || *worker.Name != "worker" || worker.Constraints[0].RTarget != "n2" {
		t.Fatalf("groups %s %v / %s %v", *web.Name, web.Constraints[0], *worker.Name, worker.Constraints[0])
	}
	binds := worker.Tasks[0].Config["volumes"].([]string)
	if strings.Join(binds, " ") != "/opt/v/a1:/data/worker/a:ro /opt/v/b1:/data/worker/b:ro" {
		t.Fatalf("binds %v", binds)
	}
	script := worker.Tasks[0].Config["args"].([]string)[0]
	for _, want := range []string{"--tag shop--prod--cms --tag flotila-svc=worker", "/data/worker;", "--keep-daily 14 --keep-tag flotila-pinned --prune", "--retry-lock"} {
		if !strings.Contains(script, want) {
			t.Errorf("script misses %q:\n%s", want, script)
		}
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v %s", err, out)
		}
	}
}

func TestVolumeRestoreJob(t *testing.T) {
	a := volumeApp()
	job := VolumeRestoreJob(a, "r1", "abcdef12", "worker", []VolumeLoc{
		{Service: "web", Volume: "content", NodeID: "n1", HostPath: "/opt/v/c1"},
		{Service: "worker", Volume: "a", NodeID: "n2", HostPath: "/opt/v/a1"},
		{Service: "worker", Volume: "b", NodeID: "n2", HostPath: "/opt/v/b1"},
	})
	tg := job.TaskGroups[0]
	task := tg.Tasks[0]
	if job.Meta["flotila.restore"] != "r1" || job.Meta["flotila.service"] != "worker" || tg.Constraints[0].RTarget != "n2" || task.Name != "restore" ||
		strings.Join(task.Config["volumes"].([]string), " ") != "/opt/v/a1:/data/worker/a /opt/v/b1:/data/worker/b" {
		t.Fatalf("job %v %v %v", job.Meta, tg.Constraints, task.Config["volumes"])
	}
	script := task.Config["args"].([]string)[0]
	if !strings.Contains(script, `restic restore abcdef12:/data/worker/a --target /data/worker/a --delete`) {
		t.Fatalf("script:\n%s", script)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v %s", err, out)
		}
	}
	// The service being restored runs no instance.
	a.Restoring = &app.VolumeRestore{Service: "worker"}
	for _, g := range AppJob(a).TaskGroups {
		if want := map[string]int{"web": 1, "worker": 0, "cron": 2}[*g.Name]; *g.Count != want {
			t.Errorf("%s count %d, want %d", *g.Name, *g.Count, want)
		}
	}
}

func TestBackupVolumesValidate(t *testing.T) {
	a := volumeApp()
	a.Backup.Source = "/srv"
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "takes no source") {
		t.Fatalf("source: %v", err)
	}
	a = volumeApp()
	for i := range a.Services {
		a.Services[i].Volumes = nil
	}
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "no service has a volume") {
		t.Fatalf("no volumes: %v", err)
	}
	a = volumeApp()
	a.Backup = &app.Backup{Kind: "volume", Schedule: "0 3 * * *"}
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "needs source") {
		t.Fatalf("volume without source: %v", err)
	}
}
