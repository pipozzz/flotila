package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestReleaseJob(t *testing.T) {
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "acme/web:2",
		Env:       map[string]string{"A": "1"},
		Databases: []app.DBLink{{DB: "shop--prod--db", Kind: "postgres", Env: "DATABASE_URL"}},
		Release:   []string{"bin/rails", "db:migrate", "${X}"},
		Services:  []app.Service{{Name: "web", Port: 3000, CPU: 500, MemoryMB: 128}}}
	job := ReleaseJob(a, "2")
	if *job.ID != "shop--prod--web--release" || *job.Type != "batch" || job.Meta["flotila.image"] != "acme/web:2" || job.Meta["flotila.attempt"] != "2" {
		t.Fatalf("job %s %v", *job.ID, job.Meta)
	}
	task := job.TaskGroups[0].Tasks[0]
	if task.Config["image"] != "acme/web:2" || task.Config["command"] != "bin/rails" || task.Config["args"].([]string)[1] != "$${X}" {
		t.Fatalf("config %v", task.Config)
	}
	if *task.Resources.CPU != 500 || *task.Resources.MemoryMB != 256 {
		t.Fatalf("resources %d %d", *task.Resources.CPU, *task.Resources.MemoryMB)
	}
	var tmpl []string
	for _, tp := range task.Templates {
		tmpl = append(tmpl, *tp.EmbeddedTmpl)
	}
	all := strings.Join(tmpl, "\n")
	for _, s := range []string{`nomad/jobs/shop--prod--web--release"`, "nomad/jobs/shop--prod--web--release/release", "DATABASE_URL="} {
		if !strings.Contains(all, s) {
			t.Errorf("templates miss %q", s)
		}
	}
	if *job.TaskGroups[0].RestartPolicy.Attempts != 0 || *job.TaskGroups[0].ReschedulePolicy.Attempts != 0 {
		t.Fatal("a release must not be retried by Nomad")
	}
}

func TestNeedsRelease(t *testing.T) {
	a := &app.App{Image: "x:2", Released: "x:1", Release: []string{"migrate"}}
	if !a.NeedsRelease() {
		t.Fatal("new image")
	}
	a.Released = "x:2"
	if a.NeedsRelease() {
		t.Fatal("released image")
	}
	a.Release, a.Released = nil, ""
	if a.NeedsRelease() {
		t.Fatal("no release command")
	}
}
