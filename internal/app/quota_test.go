package app

import (
	"strings"
	"testing"
)

func TestQuota(t *testing.T) {
	a := &App{Services: []Service{
		{Name: "web", Count: 2, CPU: 200, MemoryMB: 256, Volumes: []Volume{{Name: "data", Path: "/data"}}},
		{Name: "worker", Count: 1, CPU: 100, MemoryMB: 128, Autoscale: &Autoscale{Min: 1, Max: 4}},
	}}
	if u := AppUsage(a); u != (Usage{CPU: 800, MemoryMB: 1024, Apps: 1, Volumes: 1}) {
		t.Fatalf("app usage %+v", u)
	}
	if u := DBUsage(&Database{CPU: 500, MemoryMB: 512}); u != (Usage{CPU: 500, MemoryMB: 512, Databases: 1, Volumes: 1}) {
		t.Fatalf("db usage %+v", u)
	}
	q := Quota{CPU: 1000, Apps: 2}
	// A new app past the CPU limit.
	err := q.Check(Usage{CPU: 1200, Apps: 2}, Usage{}, Usage{CPU: 400, Apps: 1})
	if err == nil || !strings.Contains(err.Error(), "cpu 1200 MHz of 1000 MHz") || strings.Contains(err.Error(), "apps") {
		t.Fatalf("over: %v", err)
	}
	// Over already (limit lowered), but this change does not grow CPU.
	if err := q.Check(Usage{CPU: 1500, Apps: 2}, Usage{CPU: 400, Apps: 1}, Usage{CPU: 300, Apps: 1}); err != nil {
		t.Fatalf("shrinking refused: %v", err)
	}
	if err := (Quota{}).Check(Usage{CPU: 99999}, Usage{}, Usage{CPU: 99999}); err != nil {
		t.Fatalf("no limits: %v", err)
	}
	if (Quota{Apps: -1}).Validate() == nil {
		t.Fatal("negative accepted")
	}
}

func TestQuotaVolumeSize(t *testing.T) {
	q := Quota{VolumeGB: 10}
	over := Usage{Volumes: 2, VolumeBytes: 10 * GiB}
	// A new volume while the measured sizes reach the limit.
	err := q.Check(over, Usage{Volumes: 1}, Usage{Volumes: 2})
	if err == nil || !strings.Contains(err.Error(), "volume size 10 GB of 10 GB") {
		t.Fatalf("new volume at the limit: %v", err)
	}
	// Changes that add no volume pass: existing volumes keep running.
	if err := q.Check(over, Usage{Volumes: 1, CPU: 100}, Usage{Volumes: 1, CPU: 200}); err != nil {
		t.Fatalf("no new volume refused: %v", err)
	}
	// Under the limit: allowed.
	if err := q.Check(Usage{Volumes: 2, VolumeBytes: 9 * GiB}, Usage{}, Usage{Volumes: 1}); err != nil {
		t.Fatalf("under the limit: %v", err)
	}
	if (Quota{VolumeGB: -1}).Validate() == nil {
		t.Fatal("negative volume_gb accepted")
	}
	for b, want := range map[int64]string{0: "0 GB", GiB / 2: "0.5 GB", 12*GiB + GiB/4: "12.25 GB", 3 * GiB: "3 GB"} {
		if got := FmtGB(b); got != want {
			t.Errorf("FmtGB(%d) = %q, want %q", b, got, want)
		}
	}
}
