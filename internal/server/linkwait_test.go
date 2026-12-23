package server

import (
	"testing"

	"github.com/hashicorp/nomad/api"
)

func TestAnyHealthy(t *testing.T) {
	yes, no := true, false
	run := func(ds *api.AllocDeploymentStatus) *api.AllocationListStub {
		return &api.AllocationListStub{ClientStatus: "running", DesiredStatus: "run", DeploymentStatus: ds}
	}
	for name, c := range map[string]struct {
		allocs []*api.AllocationListStub
		want   bool
	}{
		"none":        {nil, false},
		"pending":     {[]*api.AllocationListStub{{ClientStatus: "pending", DesiredStatus: "run"}}, false},
		"undecided":   {[]*api.AllocationListStub{run(&api.AllocDeploymentStatus{})}, false},
		"unhealthy":   {[]*api.AllocationListStub{run(&api.AllocDeploymentStatus{Healthy: &no})}, false},
		"healthy":     {[]*api.AllocationListStub{run(&api.AllocDeploymentStatus{Healthy: &yes})}, true},
		"no deploy":   {[]*api.AllocationListStub{run(nil)}, true},
		"stopping":    {[]*api.AllocationListStub{{ClientStatus: "running", DesiredStatus: "stop"}}, false},
		"one of many": {[]*api.AllocationListStub{run(&api.AllocDeploymentStatus{}), run(&api.AllocDeploymentStatus{Healthy: &yes})}, true},
	} {
		if got := anyHealthy(c.allocs); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
