package server

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func explainJob() *api.Job {
	v := uint64(3)
	cpu, mem := 500, 256
	name := "web"
	return &api.Job{Version: &v, TaskGroups: []*api.TaskGroup{{
		Name:     &name,
		Tasks:    []*api.Task{{Name: "app", Config: map[string]any{"image": "ghcr.io/acme/web:2"}, Resources: &api.Resources{CPU: &cpu, MemoryMB: &mem}}},
		Services: []*api.Service{{PortLabel: "http", Checks: []api.ServiceCheck{{Type: "http", Path: "/health", Timeout: 3 * time.Second}}}},
	}}}
}

func stub(version uint64, events ...*api.TaskEvent) *api.AllocationListStub {
	return &api.AllocationListStub{ID: "a1", TaskGroup: "web", JobVersion: version, ClientStatus: "pending", CreateIndex: 10,
		TaskStates: map[string]*api.TaskState{"app": {Events: events, Restarts: 4}}}
}

func TestExplain(t *testing.T) {
	job := explainJob()
	failed := &api.Deployment{ID: "d1", JobVersion: 3, Status: "failed", StatusDescription: "Failed due to progress deadline", CreateIndex: 5}
	cases := []struct {
		name   string
		dep    *api.Deployment
		evals  []*api.Evaluation
		allocs []*api.AllocationListStub
		kind   string
		reason string
		hint   string
	}{
		{name: "healthy", dep: &api.Deployment{JobVersion: 3, Status: "successful"}, kind: ""},
		{name: "placement", dep: &api.Deployment{JobVersion: 3, Status: "running"},
			evals: []*api.Evaluation{
				{ID: "e1", BlockedEval: "e2", CreateIndex: 6, FailedTGAllocs: map[string]*api.AllocationMetric{"web": {NodesEvaluated: 2, NodesExhausted: 2, DimensionExhausted: map[string]int{"memory": 2}}}},
				{ID: "e2", Status: "blocked"},
			},
			kind: "placement", reason: "memory exhausted on 2 nodes", hint: "256 MB of memory"},
		{name: "placement resolved", dep: &api.Deployment{JobVersion: 3, Status: "running"},
			evals: []*api.Evaluation{
				{ID: "e1", BlockedEval: "e2", FailedTGAllocs: map[string]*api.AllocationMetric{"web": {NodesEvaluated: 2}}},
				{ID: "e2", Status: "complete"},
			},
			kind: ""},
		{name: "image", dep: failed, allocs: []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskDriverFailure,
			DriverError: "Failed to pull `ghcr.io/acme/web:2`: Error response from daemon: manifest unknown"})},
			kind: "image_pull", reason: "ghcr.io/acme/web:2 of service web could not be pulled", hint: "no such image"},
		{name: "unauthorized", dep: failed, allocs: []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskDriverFailure,
			DriverError: "Failed to pull image: unauthorized: authentication required"})},
			kind: "image_pull", hint: "Registries"},
		{name: "settings", dep: failed, allocs: []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskDriverFailure,
			DriverError: "Failed to create container configuration for image \"web:2\" (\"sha256:40\"): command contains extra white space"})},
			kind: "config", reason: "extra white space", hint: "command"},
		{name: "oom", dep: failed, allocs: []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 137,
			Details: map[string]string{"oom_killed": "true"}})},
			kind: "oom", reason: "ran out of memory (256 MB)"},
		{name: "crash", dep: failed, allocs: []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 1})},
			kind: "crash", reason: "service web exited with code 1 (restarted 4 times)"},
		{name: "depends on", dep: failed, allocs: []*api.AllocationListStub{func() *api.AllocationListStub {
			al := stub(3)
			al.TaskStates = map[string]*api.TaskState{render.DependsTask: {Events: []*api.TaskEvent{{Type: api.TaskTerminated, ExitCode: 1}}}}
			return al
		}()}, kind: "depends_on", reason: "service web gave up waiting", hint: "start_timeout"},
		{name: "old version ignored", dep: failed, allocs: []*api.AllocationListStub{stub(2, &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 1})},
			kind: "deadline", hint: "start_timeout"},
		{name: "unhealthy", dep: &api.Deployment{JobVersion: 3, Status: "running"}, allocs: []*api.AllocationListStub{func() *api.AllocationListStub {
			al := stub(3)
			no := false
			al.ClientStatus, al.DeploymentStatus = "running", &api.AllocDeploymentStatus{Healthy: &no}
			return al
		}()}, kind: "health_check", reason: "HTTP GET /health on port http"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := explainFrom(job, job, 3, c.dep, c.evals, c.allocs)
			if e.Kind != c.kind || !strings.Contains(e.Reason, c.reason) || !strings.Contains(e.Hint, c.hint) {
				t.Fatalf("got %+v", e)
			}
			if c.kind != "" && c.kind != "placement" && c.kind != "deadline" && c.kind != "image_pull" && c.kind != "config" && e.alloc != "a1" {
				t.Fatalf("no instance for the logs: %+v", e)
			}
		})
	}
}

// A deploy whose instances run without passing the check says so long before
// Nomad gives up on it.
func TestWaitingHealth(t *testing.T) {
	now, job := time.Now(), explainJob()
	for _, c := range []struct {
		name, status string
		up           time.Duration
		kind         string
	}{{"just started", "running", 20 * time.Second, ""}, {"a while", "running", 80 * time.Second, "health_check"}, {"finished", "successful", 80 * time.Second, ""}} {
		al := stub(3)
		al.ClientStatus, al.DesiredStatus = "running", "run"
		al.TaskStates = map[string]*api.TaskState{app.MainTask: {State: "running", StartedAt: now.Add(-c.up)}}
		e := &explanation{Version: 3}
		waitingHealth(e, job, &api.Deployment{JobVersion: 3, Status: c.status}, []*api.AllocationListStub{al}, now)
		if e.Kind != c.kind || c.kind != "" && (e.Service != "web" || e.alloc != "a1" || !strings.Contains(e.Reason, "running for 1m, but its health check (HTTP GET /health")) {
			t.Errorf("%s: %+v", c.name, e)
		}
	}
}

func TestExplainCheckTypes(t *testing.T) {
	no := false
	al := stub(3)
	al.ClientStatus, al.DeploymentStatus = "running", &api.AllocDeploymentStatus{Healthy: &no}
	for _, c := range []struct {
		check       api.ServiceCheck
		typ, reason string
		hint        string
	}{
		{api.ServiceCheck{Type: "script", TaskName: "app", Command: "/bin/sh", Args: []string{"-c", "test -f /tmp/ok"}, Timeout: 3 * time.Second},
			"command", "command /bin/sh -c test -f /tmp/ok in task app", "exit 0"},
		{api.ServiceCheck{Type: "grpc", GRPCService: "acme.Api", Timeout: time.Second}, "grpc", "gRPC health acme.Api on port http", "SERVING"},
		{api.ServiceCheck{Type: "tcp"}, "tcp", "tcp on port http", "accept connections"},
	} {
		job := explainJob()
		// The metrics service of the group is not the health check.
		job.TaskGroups[0].Services = []*api.Service{
			{PortLabel: "metrics", Tags: []string{render.MetricsTag}},
			{PortLabel: "http", Checks: []api.ServiceCheck{c.check}},
		}
		e := explainFrom(job, job, 3, &api.Deployment{JobVersion: 3, Status: "running"}, nil, []*api.AllocationListStub{al})
		if e.Kind != "health_check" || e.Check != c.typ || !strings.Contains(e.Reason, c.reason) || !strings.Contains(e.Hint, c.hint) {
			t.Errorf("%s: %+v", c.typ, e)
		}
	}
}

func TestExplainOOMMemoryMax(t *testing.T) {
	job := explainJob()
	mx := 1024
	job.TaskGroups[0].Tasks[0].Resources.MemoryMaxMB = &mx
	failed := &api.Deployment{ID: "d1", JobVersion: 3, Status: "failed", CreateIndex: 5}
	e := explainFrom(job, job, 3, failed, nil, []*api.AllocationListStub{stub(3, &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 137,
		Details: map[string]string{"oom_killed": "true"}})})
	if e.Kind != "oom" || !strings.Contains(e.Reason, "256 MB reserved, up to 1024 MB") || !strings.Contains(e.Hint, "memory_max_mb") {
		t.Fatalf("got %+v", e)
	}
}
