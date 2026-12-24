package app

import (
	"strings"
	"testing"
)

func TestSeedTaskReserved(t *testing.T) {
	a := sidecarApp(Sidecar{Name: SeedTask, Image: "busybox:1.37"})
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("sidecar named seed: %v", err)
	}
	sv := Service{Volumes: []Volume{{Name: "a", Path: "/a", Seed: true}, {Name: "b", Path: "/b"}}}
	if v := sv.SeedVolumes(); len(v) != 1 || v[0].Name != "a" {
		t.Fatalf("seed volumes %v", v)
	}
}
