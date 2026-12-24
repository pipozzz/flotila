package server

import (
	"slices"
	"testing"

	"github.com/hashicorp/nomad/api"
)

func TestStraySocketAllocs(t *testing.T) {
	a := func(id, node, group, client, desired string) *api.AllocationListStub {
		return &api.AllocationListStub{ID: id, NodeID: node, TaskGroup: group, ClientStatus: client, DesiredStatus: desired}
	}
	allocs := []*api.AllocationListStub{
		// n1 set up again, both groups running: the bind one goes.
		a("old1", "n1", "collector", "running", "run"),
		a("new1", "n1", "collector-docker-volume", "running", "run"),
		// n2 set up again, the new group still pending: keep the old one.
		a("old2", "n2", "collector", "running", "run"),
		a("new2", "n2", "collector-docker-volume", "pending", "run"),
		// n3 not set up again: its bind group is right.
		a("old3", "n3", "collector", "running", "run"),
		// n4 back to binds (meta gone) with both running: the volume one goes.
		a("vol4", "n4", "agent-docker-volume", "running", "run"),
		a("bind4", "n4", "agent", "running", "run"),
		// already stopping, and a node that cannot be read: left alone.
		a("stop5", "n5", "agent", "running", "stop"),
		a("new5", "n5", "agent-docker-volume", "running", "run"),
		a("old6", "n6", "agent", "running", "run"),
		a("new6", "n6", "agent-docker-volume", "running", "run"),
	}
	mode := map[string]bool{"n1": true, "n2": true, "n3": false, "n4": false, "n5": true}
	got := straySocketAllocs(allocs, func(id string) (bool, bool) { v, ok := mode[id]; return v, ok })
	var ids []string
	for _, x := range got {
		ids = append(ids, x.ID)
	}
	slices.Sort(ids)
	if want := []string{"old1", "vol4"}; !slices.Equal(ids, want) {
		t.Fatalf("stopped %v, want %v", ids, want)
	}
}
