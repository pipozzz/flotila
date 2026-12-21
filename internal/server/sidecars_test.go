package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func sidecarTestApp() *app.App {
	return &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "ghcr.io/org/api:1",
		Release: []string{"migrate"},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 200, MemoryMB: 256, Sidecars: []app.Sidecar{
				{Name: "proxy", Image: "registry.example.com/envoy:1", CPU: 100, MemoryMB: 128},
				{Name: "seed", Image: "busybox:1.37", Lifecycle: app.LifecycleInit, CPU: 500, MemoryMB: 64},
			}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64},
		}}
}

func TestPullAuthCopiesSidecars(t *testing.T) {
	got := map[string]string{}
	for _, c := range pullAuthCopies(sidecarTestApp()) {
		got[c.path] = c.image
	}
	want := map[string]string{
		"nomad/jobs/shop--prod--api/web/app":              "ghcr.io/org/api:1",
		"nomad/jobs/shop--prod--api/web/proxy":            "registry.example.com/envoy:1",
		"nomad/jobs/shop--prod--api/web/seed":             "busybox:1.37",
		"nomad/jobs/shop--prod--api/worker/app":           "ghcr.io/org/api:1",
		"nomad/jobs/shop--prod--api--release/release/app": "ghcr.io/org/api:1",
	}
	if len(got) != len(want) {
		t.Fatalf("copies %v", got)
	}
	for p, img := range want {
		if got[p] != img {
			t.Errorf("%s: %q, want %q", p, got[p], img)
		}
	}
}

func TestExplainSidecarResources(t *testing.T) {
	job := render.AppJob(sidecarTestApp())
	r := groupResources(job, "web", "")
	if r.cpu != "200 MHz" || r.mem != "256 MB" || r.total != "600 MHz and 384 MB with its sidecars" {
		t.Fatalf("web %+v", r)
	}
	if r := groupResources(job, "web", "proxy"); r.mem != "128 MB" {
		t.Fatalf("proxy %+v", r)
	}
	if r := groupResources(job, "worker", ""); r.total != "" || r.cpu != "100 MHz" {
		t.Fatalf("worker %+v", r)
	}
	if k := taskKind(job, "web", "seed"); k != "init task seed" {
		t.Errorf("seed: %s", k)
	}
	if k := taskKind(job, "web", "proxy"); k != "sidecar proxy" {
		t.Errorf("proxy: %s", k)
	}
}
