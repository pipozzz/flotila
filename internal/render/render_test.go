package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobServices(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "acme/api:1",
		Databases: []app.DBLink{{DB: app.MakeID("shop", "staging", "pg"), Name: "pg", Env: "DATABASE_URL", Kind: "postgres"}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 64, Health: "/up", Domains: []string{"api.example.com"}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Command: []string{"bin/jobs", "--queue", "default"},
				Volumes: []app.Volume{{Name: "q", Path: "/q"}}},
		}}
	job := AppJob(a)
	if *job.ID != a.ID || len(job.TaskGroups) != 2 {
		t.Fatalf("job %s groups %d", *job.ID, len(job.TaskGroups))
	}
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	if web.Services[0].Name != "shop--staging--api-web" || web.Services[0].Tags[1] != DomainTag+"api.example.com" {
		t.Fatalf("web service %+v", web.Services[0])
	}
	if len(worker.Services) != 0 || len(worker.Networks) != 0 || *worker.Update.HealthCheck != "task_states" {
		t.Fatal("worker should have no service, port or check")
	}
	task := worker.Tasks[0]
	if task.Config["command"] != "bin/jobs" || len(task.Config["args"].([]string)) != 2 {
		t.Fatalf("command %v", task.Config)
	}
	if worker.Volumes["q"].Source != "shop--staging--api.worker.q-data" || *worker.Update.Canary != 0 {
		t.Fatal("worker volume")
	}
	// Each group reads the link passwords from its own path.
	for _, tg := range job.TaskGroups {
		found := false
		for _, tp := range tg.Tasks[0].Templates {
			if *tp.DestPath == "secrets/links.env" {
				found = true
				want := `nomad/jobs/shop--staging--api/` + *tg.Name
				if !contains(*tp.EmbeddedTmpl, want) || !contains(*tp.EmbeddedTmpl, `/pg"`) {
					t.Errorf("%s link template: %s", *tg.Name, *tp.EmbeddedTmpl)
				}
			}
		}
		if !found {
			t.Errorf("%s: no link template", *tg.Name)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
