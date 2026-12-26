package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestVolumeDrillJob(t *testing.T) {
	a := volumeApp()
	a.Backup.Drill = &app.VolumeDrill{Schedule: "0 4 * * 0"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	job := VolumeDrillJob(a)
	if *job.ID != VolumeDrillJobID(a.ID) || *job.Namespace != SystemNamespace || job.Periodic == nil || *job.Periodic.Spec != "0 4 * * 0" {
		t.Fatalf("job %+v", job)
	}
	// A group per service with volumes; none for the one without.
	if len(job.TaskGroups) != 2 || *job.TaskGroups[0].Name != "web" || *job.TaskGroups[1].Name != "worker" {
		t.Fatalf("groups %d", len(job.TaskGroups))
	}
	for _, tg := range job.TaskGroups {
		if len(tg.Volumes) > 0 || len(tg.Constraints) > 0 {
			t.Errorf("%s: claims volumes or a node", *tg.Name)
		}
		task := tg.Tasks[0]
		if task.Name != "drill" || task.Config["volumes"] != nil || !strings.Contains(*task.Templates[0].EmbeddedTmpl, `nomadVar "nomad/jobs"`) {
			t.Errorf("%s: task %+v", *tg.Name, task)
		}
		script := task.Config["args"].([]string)[0]
		if !strings.Contains(script, "--tag "+a.ID+","+ServiceTag+*tg.Name) || !strings.Contains(script, "$${want_files") {
			t.Errorf("%s: script:\n%s", *tg.Name, script)
		}
	}

	a.Backup.Kind, a.Backup.Source = "postgres", "postgres://x"
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "backup.drill: only for backup kind volumes") {
		t.Errorf("drill on kind postgres: %v", err)
	}
	a.Backup.Kind, a.Backup.Source, a.Backup.Drill.Schedule = app.BackupVolumes, "", " "
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "backup.drill needs a schedule") {
		t.Errorf("drill without a schedule: %v", err)
	}
	a.Backup.Drill.Schedule = "0 99 * * *"
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "backup.drill.schedule") {
		t.Errorf("drill with a bad schedule: %v", err)
	}
}

// TestVolumeDrillScript runs the drill's script with a fake restic that
// restores a few files, against matching and differing statistics.
func TestVolumeDrillScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, c := range []struct {
		name, stats string
		pass        bool
	}{
		{"matching", `{"total_size":30000,"total_file_count":5}`, true},
		{"close enough", `{"total_size":40000,"total_file_count":6}`, true},
		{"half missing", `{"total_size":90000,"total_file_count":20}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			// restic -q --retry-lock 5m <command> ...; restore's target is $4.
			fake := `#!/bin/sh
shift 3
case "$1" in
snapshots) echo '[{"time":"2026-12-20T03:00:00Z","short_id":"ab12cd34","id":"ab12cd34ff"}]' ;;
stats) echo '` + c.stats + `' ;;
restore) d="$4/data/web/content"; mkdir -p "$d"; head -c 10000 /dev/zero >"$d/a"; head -c 20000 /dev/zero >"$d/b" ;;
*) exit 2 ;;
esac
`
			if err := os.WriteFile(filepath.Join(bin, "restic"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sh, "-c", volumeDrillScript("shop--prod--cms", "web"))
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "DRILL_DIR="+filepath.Join(dir, "restore"))
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.pass {
				t.Fatalf("pass %v, err %v:\n%s", c.pass, err, out)
			}
			if !strings.Contains(string(out), DrillLine+"check: 5 of ") || !strings.Contains(string(out), DrillLine+`snapshot [{"time"`) {
				t.Errorf("output:\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "restore")); !os.IsNotExist(err) {
				t.Errorf("the restored copy stays: %v", err)
			}
		})
	}
}
