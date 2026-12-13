package render

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRunJob(t *testing.T) {
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "acme/web:2",
		Env:       map[string]string{"A": "1"},
		Databases: []app.DBLink{{DB: "shop--prod--db", Kind: "postgres", Env: "DATABASE_URL"}},
		Services:  []app.Service{{Name: "web", Port: 3000, CPU: 100, MemoryMB: 512}}}
	r := Run{ID: "ab12cd34", Command: []string{"bin/rake", "db:seed", "${X}"}, User: "eva", Deadline: time.Now().Add(time.Hour)}
	job := RunJob(a, r)
	if *job.ID != "shop--prod--web--run-ab12cd34" || *job.Type != "batch" || job.Meta["flotila"] != "run" ||
		job.Meta["flotila.command"] != `["bin/rake","db:seed","${X}"]` || job.Meta["flotila.user"] != "eva" {
		t.Fatalf("job %s %v", *job.ID, job.Meta)
	}
	task := job.TaskGroups[0].Tasks[0]
	if task.Config["command"] != "bin/rake" || task.Config["args"].([]string)[1] != "$${X}" || task.Config["entrypoint"] != nil {
		t.Fatalf("config %v", task.Config)
	}
	if *task.Resources.CPU != 200 || *task.Resources.MemoryMB != 512 {
		t.Fatalf("resources %d %d", *task.Resources.CPU, *task.Resources.MemoryMB)
	}
	var tmpl []string
	for _, tp := range task.Templates {
		tmpl = append(tmpl, *tp.EmbeddedTmpl)
	}
	all := strings.Join(tmpl, "\n")
	for _, s := range []string{`nomad/jobs/shop--prod--web--run-ab12cd34"`, "nomad/jobs/shop--prod--web--run-ab12cd34/run", "DATABASE_URL="} {
		if !strings.Contains(all, s) {
			t.Errorf("templates miss %q", s)
		}
	}
	if *job.TaskGroups[0].RestartPolicy.Attempts != 0 || *job.TaskGroups[0].ReschedulePolicy.Attempts != 0 {
		t.Fatal("a run must not be retried by Nomad")
	}

	// Interactive: the task sleeps until the deadline; exec runs the command.
	r.Interactive = true
	task = RunJob(a, r).TaskGroups[0].Tasks[0]
	ep, _ := task.Config["entrypoint"].([]string)
	if len(ep) != 2 || ep[0] != "sleep" || ep[1] < "3590" || task.Config["command"] != nil {
		t.Fatalf("interactive config %v", task.Config)
	}
}
