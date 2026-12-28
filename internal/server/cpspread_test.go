package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestCrowdedReplica(t *testing.T) {
	now := time.Now()
	al := func(id, node, status string, age time.Duration, version uint64) *api.AllocationListStub {
		return &api.AllocationListStub{ID: id, NodeID: node, DesiredStatus: "run", ClientStatus: status, JobVersion: version, CreateTime: now.Add(-age).UnixNano()}
	}
	old := al("old", "n1", "complete", time.Hour, 0)
	old.DesiredStatus = "stop"
	for name, c := range map[string]struct {
		allocs []*api.AllocationListStub
		want   string
	}{
		"both on one node":   {[]*api.AllocationListStub{old, al("a", "n1", "running", time.Hour, 1), al("b", "n1", "running", time.Hour, 1)}, "b"},
		"two nodes":          {[]*api.AllocationListStub{al("a", "n1", "running", time.Hour, 1), al("b", "n2", "running", time.Hour, 1)}, ""},
		"one replica":        {[]*api.AllocationListStub{al("a", "n1", "running", time.Hour, 1)}, ""},
		"just started":       {[]*api.AllocationListStub{al("a", "n1", "running", time.Hour, 1), al("b", "n1", "running", time.Minute, 1)}, ""},
		"one still starting": {[]*api.AllocationListStub{al("a", "n1", "running", time.Hour, 1), al("b", "n1", "pending", time.Hour, 1)}, ""},
		"an upgrade":         {[]*api.AllocationListStub{al("a", "n1", "running", time.Hour, 1), al("b", "n1", "running", time.Hour, 2)}, ""},
	} {
		got := ""
		if a := crowdedReplica(c.allocs, "a", now); a != nil {
			got = a.ID
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
