package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestScaling(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "prod", "api"), Name: "api", Project: "shop", Environment: "prod", Image: "acme/api:1",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 64, Health: "/", Domains: []string{"api.example.com", "Shop.example.com"},
				Autoscale: &app.Autoscale{Min: 2, Max: 6, CPU: 70, RPS: 25}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Autoscale: &app.Autoscale{Min: 1, Max: 3, Memory: 80, Cooldown: 300}},
			{Name: "cron", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	web, worker, plain := job.TaskGroups[0].Scaling, job.TaskGroups[1].Scaling, job.TaskGroups[2].Scaling
	if plain != nil || web == nil || *web.Min != 2 || *web.Max != 6 || !*web.Enabled {
		t.Fatalf("scaling %+v %+v", web, plain)
	}
	b, _ := json.Marshal(web.Policy)
	got := string(b)
	for _, want := range []string{
		`"cooldown":"120s"`, `"evaluation_interval":"30s"`,
		`{"cpu":[{"query":"avg_cpu-allocated","source":"nomad-apm","strategy":[{"target-value":[{"target":70}]}]}]}`,
		`"requests":[{"query":"(sum(rate(caddy_http_requests_total{host=~\"api\\\\.example\\\\.com|shop\\\\.example\\\\.com\"}[1m])) or vector(0)) / clamp_min(count(nomad_client_allocs_memory_usage{namespace=\"default\",job=\"shop--prod--api\",task_group=\"web\",task=\"app\"}), 1)","source":"prometheus","strategy":[{"target-value":[{"target":25}]}]}]`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("web policy lacks %s:\n%s", want, got)
		}
	}
	if b, _ := json.Marshal(worker.Policy); !strings.Contains(string(b), `"memory":[{"query":"avg_memory-allocated"`) || !strings.Contains(string(b), `"300s"`) || strings.Contains(string(b), "requests") {
		t.Errorf("worker policy %s", b)
	}
}

func TestAutoscaleValidate(t *testing.T) {
	base := func(as *app.Autoscale, domains ...string) *app.App {
		a := &app.App{ID: app.MakeID("shop", "prod", "api"), Project: "shop", Environment: "prod", Name: "api", Image: "acme/api:1", Services: []app.Service{{Name: "web", Port: 80, Count: 5, Domains: domains, Autoscale: as}}}
		a.Defaults()
		return a
	}
	a := base(&app.Autoscale{Min: 1, Max: 3, CPU: 70})
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	if a.Services[0].Count != 3 || a.Services[0].Autoscale.Cooldown != 120 {
		t.Fatalf("defaults: count %d cooldown %d", a.Services[0].Count, a.Services[0].Autoscale.Cooldown)
	}
	for _, c := range []struct {
		as   *app.Autoscale
		want string
	}{
		{&app.Autoscale{Min: 0, Max: 3, CPU: 70}, "min <= max"},
		{&app.Autoscale{Min: 1, Max: 3}, "at least one target"},
		{&app.Autoscale{Min: 1, Max: 3, RPS: 10}, "add a domain"},
		{&app.Autoscale{Min: 1, Max: 3, CPU: 170}, "1-100"},
	} {
		if err := base(c.as).Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.as, err, c.want)
		}
	}
}
