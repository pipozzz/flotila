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
