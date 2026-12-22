package render

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobShutdown(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
				Shutdown: &app.Shutdown{Timeout: "45s", Signal: "SIGQUIT", Delay: "5s"},
				Sidecars: []app.Sidecar{{Name: "proxy", Image: "envoy", Lifecycle: app.LifecycleSidecar}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	if web.ShutdownDelay == nil || *web.ShutdownDelay != 5*time.Second {
		t.Fatalf("shutdown delay %v", web.ShutdownDelay)
	}
	var main, side bool
	for _, task := range web.Tasks {
		switch task.Name {
		case "app":
			main = true
			if task.KillTimeout == nil || *task.KillTimeout != 45*time.Second || task.KillSignal != "SIGQUIT" {
				t.Fatalf("app task %v %q", task.KillTimeout, task.KillSignal)
			}
		case "proxy":
			side = true
			if task.KillTimeout != nil || task.KillSignal != "" {
				t.Fatalf("sidecar %v %q", task.KillTimeout, task.KillSignal)
			}
		}
	}
	if !main || !side {
		t.Fatalf("tasks %d", len(web.Tasks))
	}
	if worker.ShutdownDelay != nil || worker.Tasks[0].KillTimeout != nil || worker.Tasks[0].KillSignal != "" {
		t.Fatal("defaults rendered")
	}
}
