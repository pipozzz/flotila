package render

import (
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestMetricsService(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "prod", "api"), Name: "api", Project: "shop", Environment: "prod", Image: "acme/api:1",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64, Health: "/", Domains: []string{"api.example.com"},
				Metrics: &app.Metrics{}},
			{Name: "admin", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64, Health: "/", Metrics: &app.Metrics{Port: 9090, Path: "/stats", Interval: "15s"}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Metrics: &app.Metrics{Port: 9100}},
			{Name: "cron", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	web, admin, worker, cron := job.TaskGroups[0], job.TaskGroups[1], job.TaskGroups[2], job.TaskGroups[3]

	// Same port as the service: a second Consul service on "http", not routed.
	if len(web.Services) != 2 || len(web.Networks[0].DynamicPorts) != 1 {
		t.Fatalf("web services %d ports %+v", len(web.Services), web.Networks[0].DynamicPorts)
	}
	m := web.Services[1]
	if m.Name != "shop--prod--api-web-metrics" || m.PortLabel != "http" || m.Provider != "consul" || !slices.Equal(m.Tags, []string{MetricsTag}) || len(m.Checks) != 0 {
		t.Fatalf("metrics service %+v", m)
	}
	for k, v := range map[string]string{"flotila_app": a.ID, "flotila_project": "shop", "flotila_environment": "prod", "flotila_service": "web",
		"flotila_metrics_path": "/metrics", "flotila_metrics_interval": "30s"} {
		if m.Meta[k] != v {
			t.Errorf("meta %s = %q, want %q", k, m.Meta[k], v)
		}
	}
	if slices.Contains(m.Tags, Tag) {
		t.Fatal("the edge would route to the metrics service")
	}

	// A port of its own.
	am := admin.Services[1]
	ports := admin.Networks[0].DynamicPorts
	if am.PortLabel != "metrics" || len(ports) != 2 || ports[1].Label != "metrics" || ports[1].To != 9090 ||
		am.Meta["flotila_metrics_path"] != "/stats" || am.Meta["flotila_metrics_interval"] != "15s" {
		t.Fatalf("admin %+v %+v", am, ports)
	}
	if p, _ := admin.Tasks[0].Config["ports"].([]string); !slices.Equal(p, []string{"http", "metrics"}) {
		t.Fatalf("admin task ports %v", admin.Tasks[0].Config["ports"])
	}

	// A worker: a network for the metrics alone; health stays task_states.
	if len(worker.Services) != 1 || worker.Services[0].PortLabel != "metrics" || len(worker.Networks) != 1 || worker.Networks[0].DynamicPorts[0].To != 9100 ||
		*worker.Update.HealthCheck != "task_states" {
		t.Fatalf("worker %+v", worker.Services)
	}
	if p, _ := worker.Tasks[0].Config["ports"].([]string); !slices.Equal(p, []string{"metrics"}) {
		t.Fatalf("worker task ports %v", worker.Tasks[0].Config["ports"])
	}
	if len(cron.Services) != 0 || len(cron.Networks) != 0 {
		t.Fatal("cron got a metrics service")
	}
}
