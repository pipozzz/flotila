package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestPlacement(t *testing.T) {
	svc := func(name string, p *app.Placement) app.Service {
		return app.Service{Name: name, Count: 1, Placement: p}
	}
	a := &app.App{ID: "p--e--w", Image: "busybox", Services: []app.Service{svc("web", nil)}}
	job := AppJob(a)
	if job.NodePool != nil || len(job.TaskGroups[0].Constraints) != 0 || *job.TaskGroups[0].Spreads[0].Weight != 100 {
		t.Fatalf("no placement: %+v", job.TaskGroups[0])
	}

	// One required pool for every group: Nomad's own pool.
	a.Services = []app.Service{svc("web", &app.Placement{Pool: "gpu"}), svc("worker", &app.Placement{Pool: "gpu", Spread: "zone"})}
	job = AppJob(a)
	if *job.NodePool != "gpu" || len(job.TaskGroups[0].Constraints) != 0 || job.Meta["flotila.pools"] != "gpu" {
		t.Fatalf("one pool: %v %+v", *job.NodePool, job.TaskGroups[0].Constraints)
	}
	if sp := job.TaskGroups[1].Spreads; len(sp) != 2 || sp[0].Attribute != "${meta.zone}" || *sp[0].Weight != 70 {
		t.Fatalf("spread: %+v", sp)
	}
	cron := CronJob(a, app.Cron{Name: "c", Schedule: "@daily", Command: []string{"true"}})
	if cron.NodePool == nil || *cron.NodePool != "gpu" {
		t.Fatal("cron outside the app's pool")
	}

	// A mix: "all" with a constraint per group.
	a.Services = []app.Service{svc("web", nil), svc("worker", &app.Placement{Pool: "gpu"}), svc("batch", &app.Placement{Pool: "spot", Prefer: true, Spread: "none"})}
	job = AppJob(a)
	if *job.NodePool != "all" || job.Meta["flotila.pools"] != "gpu,spot" {
		t.Fatalf("mix: %v %v", *job.NodePool, job.Meta)
	}
	c := func(i int) string {
		return job.TaskGroups[i].Constraints[0].Operand + " " + job.TaskGroups[i].Constraints[0].RTarget
	}
	if c(0) != "= default" || c(1) != "= gpu" || c(2) != "regexp ^(spot|default)$" {
		t.Fatalf("constraints: %q %q %q", c(0), c(1), c(2))
	}
	if af := job.TaskGroups[2].Affinities; len(af) != 1 || af[0].RTarget != "spot" || job.TaskGroups[2].Spreads != nil {
		t.Fatalf("prefer: %+v %+v", af, job.TaskGroups[2].Spreads)
	}
	if CronJob(a, app.Cron{Name: "c", Schedule: "@daily", Command: []string{"true"}}).NodePool != nil {
		t.Fatal("cron of a mixed app pinned")
	}

	d := &app.Database{ID: "p--e--db", Kind: "postgres", Version: "17", Placement: &app.Placement{Pool: "db"}}
	d.Defaults()
	if dj := DBJob(d); dj.NodePool == nil || *dj.NodePool != "db" {
		t.Fatal("database pool")
	}
}

func TestPlacementValidate(t *testing.T) {
	for _, tc := range []struct {
		p  app.Placement
		ok bool
	}{
		{app.Placement{Pool: "gpu"}, true},
		{app.Placement{Pool: "gpu", Prefer: true, Spread: "zone"}, true},
		{app.Placement{Pool: "all"}, false},
		{app.Placement{Prefer: true}, false},
		{app.Placement{Pool: "default", Prefer: true}, false},
		{app.Placement{Spread: "a.b"}, false},
		{app.Placement{Pool: "bad pool"}, false},
	} {
		a := &app.App{ID: "p--e--w", Project: "p", Environment: "e", Name: "w", Image: "busybox", Services: []app.Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: 128, Placement: &tc.p}}}
		if err := a.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.p, err)
		}
	}
}
