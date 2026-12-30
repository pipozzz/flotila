package server

import (
	"testing"

	"github.com/hashicorp/nomad/api"
)

// A job Nomad calls running with nothing up is down.
func TestUsageJudge(t *testing.T) {
	for _, c := range []struct {
		status           string
		running, desired int
		want             string
	}{{"running", 2, 2, "running"}, {"running", 1, 2, "degraded"}, {"running", 0, 2, "down"}, {"running", 0, 0, "running"}, {"paused", 0, 2, "paused"}, {"sleeping", 0, 1, "sleeping"}} {
		r := usageRow{Status: c.status, Running: c.running, Desired: c.desired}
		if r.judge(false); r.Status != c.want {
			t.Errorf("%+v: %s", c, r.Status)
		}
	}
}

// While a deployment starts instances the app is updating, until one fails.
func TestUpdating(t *testing.T) {
	dep := func(job, status string, unhealthy int) *api.Deployment {
		return &api.Deployment{JobID: job, Status: status, TaskGroups: map[string]*api.DeploymentState{"web": {UnhealthyAllocs: unhealthy}, "worker": {}}}
	}
	up := updatingJobs([]*api.Deployment{dep("scaling", "running", 0), dep("crashing", "running", 1), dep("done", "successful", 0),
		dep("broken", "failed", 1), dep("again", "failed", 1), dep("again", "running", 0)})
	for job, want := range map[string]string{"scaling": "updating", "again": "updating", "crashing": "degraded", "done": "degraded", "broken": "degraded"} {
		r := usageRow{Status: "running", Running: 1, Desired: 2}
		if r.judge(up[job]); r.Status != want {
			t.Errorf("%s: %s, want %s", job, r.Status, want)
		}
	}
	r := usageRow{Status: "running", Running: 2, Desired: 2}
	if r.judge(true); r.Status != "running" {
		t.Errorf("all instances run: %s", r.Status)
	}
}

// A failed run's error is its exit code, not Nomad's word on restarts.
func TestTaskError(t *testing.T) {
	policy := &api.TaskEvent{Type: api.TaskNotRestarting, DisplayMessage: "Policy allows no restarts", FailsTask: true}
	exit := func(n int) *api.TaskEvent { return &api.TaskEvent{Type: api.TaskTerminated, ExitCode: n} }
	pull := &api.TaskEvent{Type: api.TaskDriverFailure, DisplayMessage: "image not found", FailsTask: true}
	for want, evs := range map[string][]*api.TaskEvent{
		"exit code 3":     {exit(3), policy},
		"image not found": {pull},
		"":                {exit(0)},
	} {
		if got := taskError(&api.TaskState{Events: evs}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
