package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestRebalancePlan(t *testing.T) {
	node := func(id, pool string, mem float64) *rebalanceNode {
		return &rebalanceNode{ID: id, Name: id, Pool: pool, mem: mem, totalMem: 3000, totalCPU: 4000, disk: 0, totalDisk: 9000}
	}
	in := func(id, node, how string, mem, disk int64) rebalanceable {
		return rebalanceable{capAlloc{ID: id, JobID: "job-" + id, Group: "g", Node: node, MemoryMB: mem, DiskMB: disk}, "", id, how}
	}
	nodes := []*rebalanceNode{node("a", "default", 2800), node("b", "default", 700), node("c", "default", 900), node("w", "workers", 0)}
	steps := rebalancePlan(nodes, []rebalanceable{in("logs", "a", "data", 600, 8500), in("metrics", "a", "data", 450, 1500), in("small", "a", "stop", 60, 300), in("web", "b", "redeploy", 128, 300)})
	var got []string
	for _, st := range steps {
		got = append(got, st.Label+">"+st.To)
	}
	// The big ones first, each to the emptier node of its pool; the small
	// one is not worth it, and nothing leaves the pool.
	if s := strings.Join(got, " "); s != "logs>b metrics>c" {
		t.Fatalf("plan: %s", s)
	}
	if nodes[0].Now <= nodes[0].After || nodes[3].After != 0 {
		t.Fatalf("loads: %+v", nodes[0])
	}
	// Two nodes relieve the full one alike: the emptier one, not the first.
	if s := rebalancePlan([]*rebalanceNode{node("a", "default", 2800), node("b", "default", 1500), node("c", "default", 700)}, []rebalanceable{in("logs", "a", "data", 500, 500)}); len(s) != 1 || s[0].To != "c" {
		t.Fatalf("emptier: %+v", s)
	}
	// No room on the disk of any other node.
	if s := rebalancePlan([]*rebalanceNode{node("a", "default", 2800), node("b", "default", 700)}, []rebalanceable{in("logs", "a", "data", 600, 9500)}); len(s) != 0 {
		t.Fatalf("disk: %+v", s)
	}
}

func TestRebalanceHow(t *testing.T) {
	web := app.Service{Name: "web", Count: 1}
	two := app.Service{Name: "api", Count: 2}
	vol := app.Service{Name: "files", Count: 1, Volumes: []app.Volume{{Name: "d", Path: "/d"}}}
	for _, c := range []struct {
		a     app.App
		group string
		want  string
	}{
		{app.App{Services: []app.Service{web}}, "web", "redeploy"},
		{app.App{Services: []app.Service{web, two}}, "api", "stop"},
		{app.App{Services: []app.Service{web, vol}}, "files", ""},
		{app.App{Services: []app.Service{web, vol}}, "web", ""}, // its redeploy would stop files
		{app.App{Services: []app.Service{two, vol}}, "api", "stop"},
		{app.App{Services: []app.Service{web}, Paused: &app.Pause{}}, "web", ""},
	} {
		if got := rebalanceHow(&c.a, c.group); got != c.want {
			t.Errorf("%s of %+v: %q, want %q", c.group, c.a.Services, got, c.want)
		}
	}
}

// A move of one of flotila's own services: the node is closed before the
// instance stops and open again as soon as the new one is placed.
func TestRebalanceStep(t *testing.T) {
	var mu sync.Mutex
	vars := map[string]*api.Variable{}
	index := uint64(1)
	eligible, stopped := map[string]string{"n1": "eligible"}, false
	var next *api.AllocationListStub
	var trace []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/v1/var/") && r.Method == "PUT":
			var v api.Variable
			json.NewDecoder(r.Body).Decode(&v)
			index++
			v.ModifyIndex = index
			vars[strings.TrimPrefix(p, "/v1/var/")] = &v
			json.NewEncoder(w).Encode(v)
		case strings.HasPrefix(p, "/v1/var/") && vars[strings.TrimPrefix(p, "/v1/var/")] != nil:
			json.NewEncoder(w).Encode(vars[strings.TrimPrefix(p, "/v1/var/")])
		case p == "/v1/allocation/old":
			a := api.Allocation{ID: "old", DesiredStatus: "run", ClientStatus: "running"}
			if stopped {
				a.DesiredStatus = "stop"
			}
			json.NewEncoder(w).Encode(a)
		case p == "/v1/allocation/old/stop":
			stopped = true
			trace = append(trace, "stop while "+eligible["n1"])
			json.NewEncoder(w).Encode(map[string]any{"EvalID": "e"})
		case p == "/v1/node/n1":
			json.NewEncoder(w).Encode(api.Node{ID: "n1", SchedulingEligibility: eligible["n1"]})
		case p == "/v1/node/n1/eligibility":
			var b struct{ Eligibility string }
			json.NewDecoder(r.Body).Decode(&b)
			eligible["n1"] = b.Eligibility
			trace = append(trace, b.Eligibility)
			json.NewEncoder(w).Encode(map[string]any{})
		case p == "/v1/job/flotila-logs/allocations":
			out := []*api.AllocationListStub{}
			if next != nil {
				out = append(out, next)
			}
			json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c, store: store.New(c)}
	t0 := time.Now().UTC()
	step := func(id string) store.RebalanceStep {
		return store.RebalanceStep{ID: id, Job: "flotila-logs", Namespace: "flotila-system", Group: "store", From: "n1", FromName: "n1", How: "data", Label: "Central logs", Status: "pending"}
	}
	run := &store.Rebalance{By: "ada", Started: t0, Status: "running", Steps: []store.RebalanceStep{step("old"), step("gone")}}
	if err := s.store.PutRebalance(run); err != nil {
		t.Fatal(err)
	}
	do := func(at time.Time) *store.Rebalance {
		t.Helper()
		r, err := s.store.GetRebalance()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.stepRebalance(context.Background(), r, at); err != nil {
			t.Fatal(err)
		}
		r, _ = s.store.GetRebalance()
		return r
	}
	if r := do(t0); r.Steps[0].Status != "moving" || r.Cordoned != "n1" || !stopped {
		t.Fatalf("begin: %+v", r)
	}
	if r := do(t0.Add(5 * time.Second)); r.Cordoned != "n1" {
		t.Fatalf("not placed yet, but open: %+v", r)
	}
	next = &api.AllocationListStub{ID: "new", TaskGroup: "store", NodeID: "n2", NodeName: "n2", DesiredStatus: "run", ClientStatus: "pending", CreateTime: t0.Add(6 * time.Second).UnixNano()}
	if r := do(t0.Add(10 * time.Second)); r.Cordoned != "" || r.Steps[0].Status != "moving" {
		t.Fatalf("placed: %+v", r)
	}
	next.ClientStatus = "running"
	if r := do(t0.Add(30 * time.Second)); r.Steps[0].Status != "done" || r.Steps[0].To != "n2" {
		t.Fatalf("done: %+v", r)
	}
	// The next one does not run any more.
	if r := do(t0.Add(35 * time.Second)); r.Steps[1].Status != "skipped" {
		t.Fatalf("gone: %+v", r)
	}
	if r := do(t0.Add(40 * time.Second)); r.Status != "done" || r.Cordoned != "" || eligible["n1"] != "eligible" {
		t.Fatalf("end: %+v", r)
	}
	if got := strings.Join(trace[:3], ", "); got != "ineligible, stop while ineligible, eligible" {
		t.Fatalf("order: %s", got)
	}

	// Stop: what has not begun is cancelled.
	run, _ = s.store.GetRebalance()
	run.Status, run.Stopping, run.Steps = "running", true, []store.RebalanceStep{step("old")}
	if err := s.store.PutRebalance(run); err != nil {
		t.Fatal(err)
	}
	if r := do(t0); r.Status != "stopped" || r.Steps[0].Status != "cancelled" {
		t.Fatalf("stop: %+v", r)
	}
}
