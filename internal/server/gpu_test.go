package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func TestCheckGPU(t *testing.T) {
	var gpuNode atomic.Bool
	var reads atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/nodes" || r.URL.Query().Get("resources") != "true" {
			http.NotFound(w, r)
			return
		}
		reads.Add(1)
		nodes := []*api.NodeListStub{
			{ID: "n1", Name: "cpu-1", Status: "ready", NodePool: "default", NodeResources: &api.NodeResources{}},
			{ID: "n3", Name: "gone", Status: "down", NodeResources: &api.NodeResources{Devices: []*api.NodeDeviceResource{
				{Vendor: "nvidia", Type: "gpu", Name: "H100", Instances: []*api.NodeDevice{{ID: "g", Healthy: true}}}}}},
		}
		if gpuNode.Load() {
			nodes = append(nodes, &api.NodeListStub{ID: "n2", Name: "gpu-1", Status: "ready", NodeResources: &api.NodeResources{Devices: []*api.NodeDeviceResource{
				{Vendor: "nvidia", Type: "gpu", Name: "NVIDIA A100-SXM4-40GB", Instances: []*api.NodeDevice{{ID: "a", Healthy: true}, {ID: "b", Healthy: true}, {ID: "c"}}}}}})
		}
		json.NewEncoder(w).Encode(nodes)
	}))
	defer ts.Close()
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c}
	mk := func(g *app.GPU) *app.App {
		return &app.App{Services: []app.Service{{Name: "web", GPU: g}}}
	}
	if err := s.checkGPU(mk(nil), nil); err != nil || reads.Load() != 0 {
		t.Fatalf("no gpu: %v, %d reads", err, reads.Load())
	}
	// No ready node has one (the down node's H100 does not count).
	err = s.checkGPU(mk(&app.GPU{Count: 1, Model: "H100"}), nil)
	if err == nil || !strings.Contains(err.Error(), "no ready node has 1 gpu (model H100)") || !strings.Contains(err.Error(), "GPUs of the ready nodes: none") ||
		!strings.Contains(err.Error(), "device plugin") {
		t.Fatalf("none: %v", err)
	}
	// Kept as stored: allowed while the node is away.
	if err := s.checkGPU(mk(&app.GPU{Count: 1, Model: "H100"}), mk(&app.GPU{Count: 1, Model: "H100"})); err != nil {
		t.Fatalf("kept: %v", err)
	}
	// The node joins: the refusal path reads the list again at once.
	gpuNode.Store(true)
	if err := s.checkGPU(mk(&app.GPU{Count: 2, Vendor: "nvidia", Model: "a100"}), nil); err != nil {
		t.Fatalf("fits: %v", err)
	}
	n := reads.Load()
	if err := s.checkGPU(mk(&app.GPU{Count: 1}), nil); err != nil || reads.Load() != n {
		t.Fatalf("cached: %v, %d reads", err, reads.Load()-n)
	}
	// Three devices, one unhealthy: three do not fit.
	err = s.checkGPU(mk(&app.GPU{Count: 3, Vendor: "nvidia"}), nil)
	if err == nil || !strings.Contains(err.Error(), "gpu-1: 3 nvidia/gpu NVIDIA A100-SXM4-40GB (1 unhealthy)") {
		t.Fatalf("unhealthy: %v", err)
	}
	if err := s.checkGPU(mk(&app.GPU{Count: 1, Vendor: "amd"}), nil); err == nil {
		t.Fatal("other vendor")
	}
}

func TestUsedDevices(t *testing.T) {
	allocs := []*api.AllocationListStub{
		{NodeID: "n2", ClientStatus: "running", DesiredStatus: "run", AllocatedResources: &api.AllocatedResources{Tasks: map[string]*api.AllocatedTaskResources{
			"app": {Devices: []*api.AllocatedDeviceResource{{Vendor: "nvidia", Type: "gpu", Name: "T4", DeviceIDs: []string{"a", "b"}}}}}}},
		{NodeID: "n2", ClientStatus: "complete", DesiredStatus: "stop", AllocatedResources: &api.AllocatedResources{Tasks: map[string]*api.AllocatedTaskResources{
			"app": {Devices: []*api.AllocatedDeviceResource{{Vendor: "nvidia", Type: "gpu", Name: "T4", DeviceIDs: []string{"c"}}}}}}},
	}
	if got := usedDevices(allocs)["n2"]["nvidia/gpu/T4"]; got != 2 {
		t.Fatalf("used %d", got)
	}
}

func TestExplainMissingDevice(t *testing.T) {
	a := &app.App{ID: "shop--prod--ml", Project: "shop", Environment: "prod", Name: "ml", Image: "nginx",
		Services: []app.Service{{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64, GPU: &app.GPU{Count: 1, Vendor: "nvidia", Model: "A100"}}}}
	job := render.AppJob(a)
	v := uint64(3)
	job.Version = &v
	evals := []*api.Evaluation{
		{ID: "e1", BlockedEval: "e2", CreateIndex: 6, FailedTGAllocs: map[string]*api.AllocationMetric{"web": {NodesEvaluated: 1, NodesFiltered: 1,
			ConstraintFiltered: map[string]int{"missing devices": 1}}}},
		{ID: "e2", Status: "blocked"},
	}
	e := explainFrom(job, job, 3, &api.Deployment{JobVersion: 3, Status: "running"}, evals, nil)
	if e.Kind != "placement" || !strings.Contains(e.Reason, "1 node filtered by missing devices") || !strings.Contains(e.Reason, "it asks for 1 nvidia/gpu (model A100)") ||
		!strings.Contains(e.Hint, "device plugin") {
		t.Fatalf("%+v", e)
	}
}
