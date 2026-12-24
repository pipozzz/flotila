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

// A linked database still starting (WaitLinks, #622): every service waits
// for it, once, besides its own depends_on; without it no waiter.
func TestAppJobWaitLinks(t *testing.T) {
	mk := func() *app.App {
		return &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
			Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL", Kind: "postgres"}},
			Services: []app.Service{
				{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64, DependsOn: []app.Dependency{{Database: "pg"}}},
				{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64},
			}}
	}
	a := mk()
	if job := AppJob(a); len(job.TaskGroups[1].Tasks) != 1 || len(job.TaskGroups[0].Tasks) != 2 {
		t.Fatalf("without WaitLinks: %d/%d tasks", len(job.TaskGroups[0].Tasks), len(job.TaskGroups[1].Tasks))
	}
	a.WaitLinks = []string{"pg", "gone"}
	job := AppJob(a)
	for _, tg := range job.TaskGroups {
		if len(tg.Tasks) != 2 || tg.Tasks[0].Name != DependsTask || len(tg.Tasks[0].Templates) != 1 ||
			!strings.Contains(*tg.Tasks[0].Templates[0].EmbeddedTmpl, `service "shop--prod--pg"`) {
			t.Fatalf("%s: %v", *tg.Name, tg.Tasks)
		}
	}
	if len(a.Services[1].DependsOn) != 0 || len(a.Services[0].DependsOn) != 1 {
		t.Fatalf("spec changed: %+v", a.Services)
	}
}

func TestAppJobDependsOnOtherApp(t *testing.T) {
	a := &app.App{ID: "shop--prod--front", Project: "shop", Environment: "prod", Name: "front", Image: "nginx",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
				DependsOn: []app.Dependency{{App: "api", Consul: "shop--prod--api-web"}, {App: "gone"}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, DependsOn: []app.Dependency{{App: "gone", Service: "web"}}},
		}}
	job := AppJob(a)
	web := job.TaskGroups[0]
	if len(web.Tasks) != 2 || web.Tasks[0].Name != DependsTask || len(web.Tasks[0].Templates) != 1 ||
		!strings.Contains(*web.Tasks[0].Templates[0].EmbeddedTmpl, `service "shop--prod--api-web"`) {
		t.Fatalf("web %+v", web.Tasks)
	}
	if script := web.Tasks[0].Config["args"].([]string)[0]; !strings.Contains(script, "wait_for /local/depends/0 'app api (shop--prod--api-web, healthy)'") {
		t.Errorf("script %s", script)
	}
	// A target that is gone (no Consul name) is nothing to wait for.
	if w := job.TaskGroups[1]; len(w.Tasks) != 1 || *w.Update.HealthyDeadline != *web.Update.HealthyDeadline-startTimeout(a, &a.Services[0]) {
		t.Errorf("worker %+v %v", w.Tasks, *w.Update.HealthyDeadline)
	}
}
