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

func TestScalingMetric(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "prod", "api"), Name: "api", Project: "shop", Environment: "prod", Image: "acme/api:1",
		Databases: []app.DBLink{{DB: app.MakeID("shop", "prod", "cache"), Name: "cache", Kind: "redis", Env: "REDIS_URL"}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 64, Health: "/", Metrics: &app.Metrics{},
				Autoscale: &app.Autoscale{Min: 1, Max: 6, Metric: &app.AutoscaleMetric{Target: 20,
					Query: &app.MetricQuery{Metric: "http_in_flight", Func: app.MetricAvg, Service: "web"}}}},
			{Name: "jobs", Count: 1, CPU: 100, MemoryMB: 64, Autoscale: &app.Autoscale{Min: 1, Max: 10, Metric: &app.AutoscaleMetric{Target: 100,
				Queue: &app.AutoscaleQueue{Database: "cache", Name: "queue:default"}}}},
			{Name: "rate", Count: 1, CPU: 100, MemoryMB: 64, Autoscale: &app.Autoscale{Min: 1, Max: 10, CPU: 80, Metric: &app.AutoscaleMetric{Target: 5,
				Query: &app.MetricQuery{Metric: "jobs_done_total", Func: app.MetricRate, Window: 300}}}},
		}}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	job := AppJob(a)
	pol := func(i int) string {
		b, _ := json.Marshal(job.TaskGroups[i].Scaling.Policy)
		return string(b)
	}
	inst := func(svc string) string {
		return `clamp_min(count(nomad_client_allocs_memory_usage{namespace=\"default\",job=\"shop--prod--api\",task_group=\"` + svc + `\",task=\"app\"}), 1)`
	}
	for i, want := range []string{
		`"metric":[{"query":"avg (avg_over_time(http_in_flight{flotila_app=\"shop--prod--api\",flotila_service=\"web\"}[120s]))","source":"prometheus","strategy":[{"target-value":[{"target":20}]}]}]`,
		`"metric":[{"query":"(max(flotila_autoscale_queue_depth{flotila_app=\"shop--prod--api\",flotila_service=\"jobs\"})) / ` + inst("jobs") + `","source":"prometheus","strategy":[{"target-value":[{"target":100}]}]}]`,
		`"metric":[{"query":"(sum (rate(jobs_done_total{flotila_app=\"shop--prod--api\"}[300s]))) / ` + inst("rate") + `"`,
	} {
		if got := pol(i); !strings.Contains(got, want) {
			t.Errorf("group %d lacks %s:\n%s", i, want, got)
		}
	}
	if !strings.Contains(pol(2), `"cpu":`) {
		t.Errorf("rate keeps its cpu target: %s", pol(2))
	}
}

func TestAutoscaleMetricValidate(t *testing.T) {
	base := func(m *app.AutoscaleMetric, metrics bool, links ...app.DBLink) *app.App {
		a := &app.App{ID: app.MakeID("shop", "prod", "api"), Project: "shop", Environment: "prod", Name: "api", Image: "acme/api:1", Databases: links,
			Services: []app.Service{{Name: "web", Port: 80, Count: 1, Autoscale: &app.Autoscale{Min: 1, Max: 3, Metric: m}}}}
		if metrics {
			a.Services[0].Metrics = &app.Metrics{}
		}
		a.Defaults()
		return a
	}
	redis := app.DBLink{DB: app.MakeID("shop", "prod", "cache"), Name: "cache", Kind: "redis", Env: "REDIS_URL"}
	pg := app.DBLink{DB: app.MakeID("shop", "prod", "main"), Name: "main", Kind: "postgres", Env: "DATABASE_URL"}
	q := &app.MetricQuery{Metric: "pending", Func: app.MetricAvg}
	if err := base(&app.AutoscaleMetric{Target: 3, Query: q}, true).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := base(&app.AutoscaleMetric{Target: 3, Queue: &app.AutoscaleQueue{Database: "cache", Name: "bull:mail:wait"}}, false, redis).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		a    *app.App
		want string
	}{
		{base(&app.AutoscaleMetric{Target: 0, Query: q}, true), "target: a number above 0"},
		{base(&app.AutoscaleMetric{Target: 1}, true), "set query"},
		{base(&app.AutoscaleMetric{Target: 1, Query: q, Queue: &app.AutoscaleQueue{Database: "cache", Name: "q"}}, true, redis), "not both"},
		{base(&app.AutoscaleMetric{Target: 1, Query: q}, false), "no service of the app has metrics"},
		{base(&app.AutoscaleMetric{Target: 1, Query: &app.MetricQuery{Metric: "x", Func: app.MetricAvg, By: "queue"}}, true), "leave by out"},
		{base(&app.AutoscaleMetric{Target: 1, Query: &app.MetricQuery{Metric: "x", Func: app.MetricAvg, Service: "nope"}}, true), `service "nope"`},
		{base(&app.AutoscaleMetric{Target: 1, Queue: &app.AutoscaleQueue{Database: "cache", Name: "q"}}, false), "link it to the app first"},
		{base(&app.AutoscaleMetric{Target: 1, Queue: &app.AutoscaleQueue{Database: "main", Name: "q"}}, false, pg), "is postgres"},
		{base(&app.AutoscaleMetric{Target: 1, Queue: &app.AutoscaleQueue{Database: "cache", Name: "a b"}}, false, redis), "name: the redis key"},
	} {
		if err := c.a.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.a.Services[0].Autoscale.Metric, err, c.want)
		}
	}
	// A copy without the queue's database drops the target, and the
	// autoscaling with it when nothing else is left.
	a := base(&app.AutoscaleMetric{Target: 3, Queue: &app.AutoscaleQueue{Database: "cache", Name: "q"}}, false)
	a.DropUnlinkedDependencies()
	if a.Services[0].Autoscale != nil || a.Services[0].Count < 1 {
		t.Fatalf("dropped: %+v count %d", a.Services[0].Autoscale, a.Services[0].Count)
	}
}
