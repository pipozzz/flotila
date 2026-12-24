package render

import (
	"reflect"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestEntrypoint(t *testing.T) {
	a := &app.App{ID: "shop--prod--mail", Project: "shop", Environment: "prod", Name: "mail", Image: "axllent/mailpit:v1.21",
		Release: []string{"migrate"},
		Services: []app.Service{
			{Name: "web", Port: 8025, Count: 1, CPU: 100, MemoryMB: 64, Entrypoint: []string{"sh", "-c"}, Command: []string{"exec mailpit --db ${DB}"},
				Sidecars: []app.Sidecar{{Name: "side", Image: "busybox:1.37", CPU: 20, MemoryMB: 32, Entrypoint: []string{"httpd"}, Command: []string{"-f"}},
					{Name: "plain", Image: "busybox:1.37", CPU: 20, MemoryMB: 32}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64}},
		Cron: []app.Cron{{Name: "own", Schedule: "0 3 * * *", Command: []string{"x"}, Entrypoint: []string{"/bin/tool"}, CPU: 10, MemoryMB: 16},
			{Name: "inherit", Schedule: "0 3 * * *", Command: []string{"x"}, CPU: 10, MemoryMB: 16}}}
	ep := func(c map[string]any) any { return c["entrypoint"] }
	var web, worker map[string]any
	for _, tg := range AppJob(a).TaskGroups {
		for _, tk := range tg.Tasks {
			switch *tg.Name + "/" + tk.Name {
			case "web/app":
				web = tk.Config
			case "worker/app":
				worker = tk.Config
			case "web/side":
				if !reflect.DeepEqual(ep(tk.Config), []string{"httpd"}) {
					t.Errorf("sidecar entrypoint %v", ep(tk.Config))
				}
			case "web/plain":
				if ep(tk.Config) != nil {
					t.Errorf("plain sidecar entrypoint %v", ep(tk.Config))
				}
			}
		}
	}
	if web == nil || worker == nil {
		t.Fatal("tasks missing")
	}
	if !reflect.DeepEqual(ep(web), []string{"sh", "-c"}) || web["command"] != "exec mailpit --db $${DB}" {
		t.Errorf("web config %v", web)
	}
	if ep(worker) != nil {
		t.Errorf("worker entrypoint %v", ep(worker))
	}
	if got := ep(CronJob(a, a.Cron[0]).TaskGroups[0].Tasks[0].Config); !reflect.DeepEqual(got, []string{"/bin/tool"}) {
		t.Errorf("cron own %v", got)
	}
	if got := ep(CronJob(a, a.Cron[1]).TaskGroups[0].Tasks[0].Config); !reflect.DeepEqual(got, []string{"sh", "-c"}) {
		t.Errorf("cron inherit %v", got)
	}
	if got := ep(ReleaseJob(a, "1").TaskGroups[0].Tasks[0].Config); !reflect.DeepEqual(got, []string{"sh", "-c"}) {
		t.Errorf("release %v", got)
	}
	job := Run{ID: "r1", Command: []string{"echo"}, User: "u", Deadline: time.Now().Add(time.Hour)}
	if got := ep(RunJob(a, job).TaskGroups[0].Tasks[0].Config); !reflect.DeepEqual(got, []string{"sh", "-c"}) {
		t.Errorf("one-off %v", got)
	}
	job.Interactive = true
	if got, _ := ep(RunJob(a, job).TaskGroups[0].Tasks[0].Config).([]string); len(got) == 0 || got[0] != "sleep" {
		t.Errorf("interactive %v", got)
	}
}
