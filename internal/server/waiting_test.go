package server

import (
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func TestBuildSize(t *testing.T) {
	node := func(pool string, cpu, mem int64) app.CapNode { return app.CapNode{Pool: pool, CPU: cpu, MemoryMB: mem} }
	for _, c := range []struct {
		name     string
		nodes    []app.CapNode
		grows    bool
		cpu, mem int
	}{
		{"room for a full one", []app.CapNode{node("default", 500, 9000), node("default", 4000, 4000)}, false, 1000, 2048},
		{"a 4 GB server", []app.CapNode{node("default", 1500, 1038)}, false, 1000, 1024},
		{"little CPU left", []app.CapNode{node("default", 300, 1500)}, false, 300, 1472},
		{"full", []app.CapNode{node("default", 850, 62)}, false, render.BuildMinCPU, render.BuildMinMemoryMB},
		{"full, autoscaled", []app.CapNode{node("default", 850, 1038)}, true, 1000, 2048},
		{"room in another pool only", []app.CapNode{node("gpu", 8000, 32000), node("default", 900, 700)}, false, 900, 640},
	} {
		if cpu, mem := buildSize(c.nodes, app.DefaultPool, c.grows); cpu != c.cpu || mem != c.mem {
			t.Errorf("%s: %d MHz, %d MB", c.name, cpu, mem)
		}
	}
	a := &app.App{ID: "p--e--web", Project: "p", Source: &app.GitSource{Repo: "https://example.com/x.git"}}
	small := render.BuildJob(a, "b1", "main", render.BuildOpts{Registry: "r:5000", CPU: 300, MemoryMB: 640}).TaskGroups[0].Tasks[0]
	if *small.Resources.CPU != 300 || *small.Resources.MemoryMB != 640 || small.Config["memory_hard_limit"] != render.BuildMemoryMB {
		t.Errorf("small build: %v %v", *small.Resources.MemoryMB, small.Config["memory_hard_limit"])
	}
	full := render.BuildJob(a, "b1", "main", render.BuildOpts{Registry: "r:5000"}).TaskGroups[0].Tasks[0]
	if *full.Resources.MemoryMB != render.BuildMemoryMB || full.Config["memory_hard_limit"] != nil {
		t.Errorf("full build: %v %v", *full.Resources.MemoryMB, full.Config["memory_hard_limit"])
	}
}

func TestWaitingReason(t *testing.T) {
	a := &app.App{ID: "p--e--web", Project: "p", Source: &app.GitSource{Repo: "https://example.com/x.git"}}
	job := render.BuildJob(a, "b1", "main", render.BuildOpts{Registry: "r:5000"})
	evals := []*api.Evaluation{
		{ID: "1", Status: "complete", BlockedEval: "2", FailedTGAllocs: map[string]*api.AllocationMetric{"build": {NodesEvaluated: 1, NodesExhausted: 1, DimensionExhausted: map[string]int{"memory": 1}}}},
		{ID: "2", Status: "blocked"},
	}
	got := waitingReason(job, evals)
	for _, w := range []string{"waiting for room on a node (memory exhausted on 1 node; it needs 2 GiB of memory and 1000 MHz of CPU)", "starts by itself"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q lacks %q", got, w)
		}
	}
	if got := waitingReason(job, evals[1:]); got != "" {
		t.Errorf("not blocked: %q", got)
	}
}

// A running build stopped for a newer one did not succeed.
func TestReplacedBuildStatus(t *testing.T) {
	al := &api.AllocationListStub{ClientStatus: "complete", DesiredStatus: "stop", TaskStates: map[string]*api.TaskState{
		"build": {State: "dead", Events: []*api.TaskEvent{{Type: api.TaskStarted}, {Type: api.TaskTerminated}, {Type: api.TaskKilled}}}}}
	if got := allocBuildStatus(al); got != "skipped" {
		t.Errorf("killed: %s", got)
	}
	al.TaskStates["build"].Events = al.TaskStates["build"].Events[:2]
	if got := allocBuildStatus(al); got != "succeeded" {
		t.Errorf("finished: %s", got)
	}
}
