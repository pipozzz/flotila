package render

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

func healthApp(svcs ...app.Service) *app.App {
	a := &app.App{ID: app.MakeID("shop", "prod", "api"), Name: "api", Project: "shop", Environment: "prod", Image: "acme/api:1", Services: svcs}
	a.Defaults()
	return a
}

func TestHealthPathUnchanged(t *testing.T) {
	// Without health, a service renders exactly as before health types.
	a := healthApp(app.Service{Name: "web", Port: 8080, Count: 1, Health: "/up", Domains: []string{"api.example.com"}})
	tg := AppJob(a).TaskGroups[0]
	want := api.ServiceCheck{Type: "http", Path: "/up", Header: map[string][]string{"X-Forwarded-Proto": {"https"}},
		Interval: 10 * time.Second, Timeout: 3 * time.Second}
	if len(tg.Services) != 1 || !reflect.DeepEqual(tg.Services[0].Checks, []api.ServiceCheck{want}) || *tg.Update.HealthCheck != "checks" {
		t.Fatalf("checks %+v", tg.Services[0].Checks)
	}
	// health {path} with the defaults is the same job as health_path.
	b := healthApp(app.Service{Name: "web", Port: 8080, Count: 1, Domains: []string{"api.example.com"}, Check: &app.HealthCheck{Type: "http", Path: "/up"}})
	if b.Services[0].Health != "/up" || b.Services[0].Check.Type != "" {
		t.Fatalf("normalized %+v", b.Services[0])
	}
	j1, _ := json.Marshal(AppJob(a))
	j2, _ := json.Marshal(AppJob(b))
	if string(j1) != string(j2) {
		t.Fatalf("health {path} differs from health_path:\n%s\n%s", j1, j2)
	}
	// A worker without health: no service, task states.
	w := healthApp(app.Service{Name: "worker", Count: 1})
	if g := AppJob(w).TaskGroups[0]; len(g.Services) != 0 || *g.Update.HealthCheck != "task_states" {
		t.Fatal("worker without a check")
	}
}

func TestHealthTypes(t *testing.T) {
	a := healthApp(
		app.Service{Name: "web", Port: 8080, Count: 1, Health: "/old", Check: &app.HealthCheck{
			Headers: map[string]string{"x-token": "t", "x-forwarded-proto": "http"}, Host: "api.internal", Interval: "30s", Timeout: "5s", Failures: 3}},
		app.Service{Name: "rpc", Port: 9000, Count: 1, Check: &app.HealthCheck{Type: "grpc", GRPCService: "acme.Api"}},
		app.Service{Name: "raw", Port: 7000, Count: 1, Check: &app.HealthCheck{Type: "tcp", Failures: 2, Grace: "1m"}},
		app.Service{Name: "jobs", Count: 1, Check: &app.HealthCheck{Type: "command", Command: []string{"/bin/sh", "-c", "test -f /tmp/ok"}}},
	)
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	job := AppJob(a)
	c := func(i int) api.ServiceCheck { return job.TaskGroups[i].Services[0].Checks[0] }

	web := c(0)
	if web.Type != "http" || web.Path != "/old" || web.Interval != 30*time.Second || web.Timeout != 5*time.Second ||
		web.Header["X-Forwarded-Proto"][0] != "http" || web.Header["X-Token"][0] != "t" || web.Header["Host"][0] != "api.internal" {
		t.Fatalf("http %+v", web)
	}
	if web.CheckRestart == nil || web.CheckRestart.Limit != 3 || *web.CheckRestart.Grace != 30*time.Second {
		t.Fatalf("check_restart %+v", web.CheckRestart)
	}
	if a.Services[0].Health != "/old" || a.Services[0].Check.Path != "/old" {
		t.Fatal("health_path should fill an empty health.path")
	}
	if g := c(1); g.Type != "grpc" || g.GRPCService != "acme.Api" || g.CheckRestart != nil {
		t.Fatalf("grpc %+v", g)
	}
	if r := c(2); r.Type != "tcp" || r.CheckRestart.Limit != 2 || *r.CheckRestart.Grace != time.Minute {
		t.Fatalf("tcp %+v", r)
	}
	jobs := job.TaskGroups[3]
	sc := jobs.Services[0]
	if sc.PortLabel != "" || len(sc.Tags) != 0 || sc.Name != a.ConsulName("jobs") || *jobs.Update.HealthCheck != "checks" {
		t.Fatalf("worker service %+v", sc)
	}
	if s := sc.Checks[0]; s.Type != "script" || s.TaskName != "app" || s.Command != "/bin/sh" || !reflect.DeepEqual(s.Args, []string{"-c", "test -f /tmp/ok"}) {
		t.Fatalf("script %+v", s)
	}
	if a.Services[3].Health != "" || a.Services[2].Health != "" {
		t.Fatal("health_path should be empty for non-http checks")
	}
}
