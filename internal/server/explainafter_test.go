package server

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestExplainAfterDeploy(t *testing.T) {
	job := explainJob()
	one := 1
	job.TaskGroups[0].Count = &one
	ok := &api.Deployment{JobVersion: 3, Status: "successful"}
	next := time.Now().Add(5 * time.Minute)
	ended := func(status string, events ...*api.TaskEvent) *api.AllocationListStub {
		al := stub(3, events...)
		al.ClientStatus, al.DesiredStatus, al.NodeName, al.FollowupEvalID = status, "run", "n5", "f1"
		return al
	}
	evals := []*api.Evaluation{{ID: "f1", Status: "pending", WaitUntil: next}}
	run := ended("running")
	replaced := ended("failed", &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 1})
	replaced.NextAllocation = "a2"
	for _, c := range []struct {
		name         string
		allocs       []*api.AllocationListStub
		kind, reason string
		next         bool
	}{
		{"running", []*api.AllocationListStub{run, replaced}, "", "", false},
		{"replaced, the new one starts", []*api.AllocationListStub{replaced, ended("pending")}, "", "", false},
		{"crash", []*api.AllocationListStub{ended("failed", &api.TaskEvent{Type: api.TaskTerminated, ExitCode: 1})}, "crash", "exited with code 1", true},
		{"exit 0", []*api.AllocationListStub{ended("failed", &api.TaskEvent{Type: api.TaskTerminated, DisplayMessage: "Exit Code: 0"})}, "stopped", "node n5 failed: Exit Code: 0", true},
		{"check", []*api.AllocationListStub{ended("failed", &api.TaskEvent{Type: api.TaskRestartSignal, DisplayMessage: "healthcheck: check \"web\" unhealthy"},
			&api.TaskEvent{Type: api.TaskTerminated, ExitCode: 137})}, "health_check", "kept failing", true},
		{"lost", []*api.AllocationListStub{ended("lost")}, "stopped", "lost with its node n5", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := explainFrom(job, job, 3, ok, evals, c.allocs)
			if e.Kind != c.kind || !strings.Contains(e.Reason, c.reason) || e.AfterDeploy != (c.kind != "") || (e.NextTry != nil) != c.next {
				t.Fatalf("got %+v", e)
			}
		})
	}
}

func TestNodeHolds(t *testing.T) {
	for _, c := range []struct {
		n    *api.Node
		want string
	}{
		{&api.Node{Name: "n5", Status: "ready", SchedulingEligibility: "eligible"}, ""},
		{&api.Node{Name: "n5", Status: "down", SchedulingEligibility: "eligible"}, "node n5 is down, and volume data of service web"},
		{&api.Node{Name: "n5", Status: "ready", SchedulingEligibility: "ineligible"}, "takes no work"},
		{nil, "node 12345678 is no longer in the cluster"},
	} {
		e := &explanation{}
		if got := nodeHolds(e, "web", "data", "12345678-aaaa", c.n); got != (c.want != "") || !strings.Contains(e.Reason, c.want) {
			t.Errorf("%+v: %v %+v", c.n, got, e)
		}
	}
}

func TestLiveStatus(t *testing.T) {
	g := func(s api.TaskGroupSummary) map[string]api.TaskGroupSummary {
		return map[string]api.TaskGroupSummary{"web": s}
	}
	for _, c := range []struct {
		status string
		sum    api.TaskGroupSummary
		want   string
	}{
		{"pending", api.TaskGroupSummary{Queued: 1}, "pending"},
		{"pending", api.TaskGroupSummary{Starting: 1, Failed: 2}, "pending"},
		{"pending", api.TaskGroupSummary{Queued: 1, Lost: 1}, "failed"},
		{"running", api.TaskGroupSummary{Failed: 3}, "running"},
	} {
		if got := liveStatus(c.status, g(c.sum)); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
