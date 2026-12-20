package render

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobDependsOn(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL", Kind: "postgres", Pooled: true}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
				DependsOn: []app.Dependency{{Database: "pg"}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, StartTimeout: "5m",
				DependsOn: []app.Dependency{{Service: "web", Condition: "started"}, {Database: "pg"}}},
			{Name: "cron", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	worker := job.TaskGroups[1]
	if len(worker.Tasks) != 2 || worker.Tasks[0].Name != DependsTask || worker.Tasks[1].Name != "app" {
		t.Fatalf("tasks %v", worker.Tasks)
	}
	w := worker.Tasks[0]
	if w.Lifecycle == nil || w.Lifecycle.Hook != "prestart" || w.Lifecycle.Sidecar || w.Consul == nil {
		t.Fatalf("lifecycle %+v consul %v", w.Lifecycle, w.Consul)
	}
	if len(w.Templates) != 2 ||
		!strings.Contains(*w.Templates[0].EmbeddedTmpl, `service "shop--prod--api-web|any"`) ||
		!strings.Contains(*w.Templates[1].EmbeddedTmpl, `service "shop--prod--pg--pool"`) ||
		*w.Templates[0].ChangeMode != "noop" || *w.Templates[1].DestPath != "local/depends/1" {
		t.Fatalf("templates %s / %s", *w.Templates[0].EmbeddedTmpl, *w.Templates[1].EmbeddedTmpl)
	}
	script := w.Config["args"].([]string)[0]
	for _, want := range []string{"+300))", "wait_for /local/depends/0 'service web (shop--prod--api-web, started)'",
		"wait_for /local/depends/1 'database pg (shop--prod--pg--pool, healthy)'", "gave up waiting"} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "${") {
		t.Errorf("Nomad would interpolate the script: %s", script)
	}
	if *worker.Update.HealthyDeadline != 10*time.Minute || *worker.Update.ProgressDeadline != 15*time.Minute {
		t.Errorf("deadlines %v %v", *worker.Update.HealthyDeadline, *worker.Update.ProgressDeadline)
	}
	if web := job.TaskGroups[0]; len(web.Tasks) != 2 || *web.Update.HealthyDeadline != 6*time.Minute {
		t.Errorf("web %v %v", web.Tasks, *web.Update.HealthyDeadline)
	}
	if cron := job.TaskGroups[2]; len(cron.Tasks) != 1 || *cron.Update.HealthyDeadline != 3*time.Minute {
		t.Errorf("no depends_on: %v", cron.Tasks)
	}
}
