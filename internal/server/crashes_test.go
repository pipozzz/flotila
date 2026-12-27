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
		if r.judge(); r.Status != c.want {
			t.Errorf("%+v: %s", c, r.Status)
		}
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
