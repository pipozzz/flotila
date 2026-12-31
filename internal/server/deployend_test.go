package server

import "testing"

func TestDeployEnd(t *testing.T) {
	for in, want := range map[string]string{
		"Failed due to progress deadline - no stable job version to auto revert to": "the new instances did not become healthy in time",
		"Failed due to unhealthy allocations - rolling back to job version 12":      "the new instances are not healthy; version 12 runs again",
		"Deployment marked as failed": "Deployment marked as failed",
	} {
		if got := deployEnd(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
