package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

func TestOOMsSince(t *testing.T) {
	now := time.Now()
	al := func(ver uint64, ago time.Duration) *api.AllocationListStub {
		return &api.AllocationListStub{TaskGroup: "web", JobVersion: ver, TaskStates: map[string]*api.TaskState{"app": {Events: []*api.TaskEvent{
			{Type: api.TaskTerminated, Time: now.Add(-ago).UnixNano(), Details: map[string]string{"oom_killed": "true"}}}}}}
	}
	allocs := []*api.AllocationListStub{al(3, 5*time.Minute), al(3, 30*time.Minute), al(3, 2*time.Hour), al(2, time.Minute)}
	if n := oomsSince(allocs, "web", 3, nil, now); n != 2 {
		t.Errorf("without a change: %d, want 2", n)
	}
	if n := oomsSince(allocs, "web", 3, &app.SizeChange{At: now.Add(-10 * time.Minute)}, now); n != 1 {
		t.Errorf("after a change: %d, want 1", n)
	}
	if n := oomsSince(allocs, "worker", 3, nil, now); n != 0 {
		t.Errorf("another service: %d", n)
	}
}

func TestSizeDeployFailed(t *testing.T) {
	at := time.Now()
	d := func(v uint64, ago time.Duration, st string) *api.Deployment {
		return &api.Deployment{JobVersion: v, CreateTime: at.Add(-ago).UnixNano(), Status: st}
	}
	// The change's deploy failed and Nomad reverted it.
	if !sizeDeployFailed([]*api.Deployment{d(6, -2*time.Minute, "successful"), d(5, -time.Minute, "failed"), d(4, time.Hour, "successful")}, at) {
		t.Error("a reverted deploy counts as failed")
	}
	// A later deploy of somebody else failed.
	if sizeDeployFailed([]*api.Deployment{d(5, -time.Minute, "successful"), d(6, -2*time.Minute, "failed")}, at) {
		t.Error("only the change's own deploy counts")
	}
	if sizeDeployFailed([]*api.Deployment{d(4, time.Hour, "failed")}, at) {
		t.Error("a deploy before the change")
	}
}

func TestRaiseBounds(t *testing.T) {
	z := &app.AutoSize{MinMemoryMB: 128, MaxMemoryMB: 512, MinCPU: 100, MaxCPU: 500}
	p := raiseBounds(z, map[string]any{"memory_mb": 768, "cpu": 300})
	up, _ := p["auto_size"].(map[string]any)
	if up["max_memory_mb"] != 768 || len(up) != 1 {
		t.Errorf("%v", p)
	}
	if p := raiseBounds(z, map[string]any{"memory_mb": 384}); p["auto_size"] != nil {
		t.Errorf("%v", p)
	}
}
