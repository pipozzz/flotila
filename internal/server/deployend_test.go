package server

import (
	"testing"

	"github.com/hashicorp/nomad/api"
)

func TestDeployEnd(t *testing.T) {
	for in, want := range map[string]string{
		"Failed due to progress deadline - no stable job version to auto revert to": "the new instances did not become healthy in time",
		"Failed due to unhealthy allocations - rolling back to job version 12":      "the new instances are not healthy; version 12 runs again",
		"Deployment marked as failed":                                 "Deployment marked as failed",
		"Deployment marked as failed - rolling back to job version 0": "the new version was aborted; version 0 runs again",
	} {
		if got := deployEnd(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Nomad's return to the version before is a successful deployment of its
// own, yet not a version somebody deployed.
func TestRevertedFrom(t *testing.T) {
	deps := []*api.Deployment{
		{JobVersion: 1, Status: "cancelled", StatusDescription: "Cancelled due to newer version of job", CreateIndex: 10},
		{JobVersion: 2, Status: "failed", StatusDescription: "Failed due to unhealthy allocations - rolling back to job version 0", CreateIndex: 20},
		{JobVersion: 3, Status: "successful", CreateIndex: 30},
		{JobVersion: 4, Status: "failed", StatusDescription: "Failed due to progress deadline - not rolling back to stable job version 3 as current job has same specification", CreateIndex: 40},
		{JobVersion: 5, Status: "successful", CreateIndex: 50},
	}
	for v, want := range map[uint64]bool{1: false, 2: false, 3: true, 4: false, 5: false} {
		if d := revertedFrom(deps, v); (d != nil) != want {
			t.Errorf("version %d: %v", v, d)
		}
	}
	if d := latestDeployment(deps); d.JobVersion != 5 {
		t.Fatal(d.JobVersion)
	}
}
