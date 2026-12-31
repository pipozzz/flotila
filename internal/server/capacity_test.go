package server

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func testCapSnapshot() *capSnapshot {
	n := func(id, name, pool string, cpu, mem, usedCPU, usedMem int64) capNode {
		return capNode{CapNode: app.CapNode{ID: id, Name: name, Pool: pool, CPU: cpu - usedCPU, MemoryMB: mem - usedMem, DiskMB: 10000},
			TotalCPU: cpu, TotalMemoryMB: mem, TotalDiskMB: 10000}
	}
	return &capSnapshot{
		Nodes: []capNode{n("a", "n1", "default", 2000, 2048, 1000, 1536), n("b", "n2", "default", 2000, 2048, 500, 1024), n("c", "w1", "workers", 4000, 4096, 0, 0)},
		Jobs: map[string][]capAlloc{"p--e--web": {
			{Node: "a", Group: "web", CPU: 500, MemoryMB: 512, DiskMB: 300},
			{Node: "b", Group: "web", CPU: 500, MemoryMB: 512, DiskMB: 300},
		}},
		Pools:   map[string]int{"default": 2, "workers": 1},
		Grows:   map[string]string{"workers": "wg"},
		Groups:  map[string][]string{"workers": {"wg"}},
		Biggest: map[string][2]int64{"default": {2000, 2048}, "workers": {4000, 4096}},
	}
}

func TestFitJobGivesBackOldInstances(t *testing.T) {
	snap := testCapSnapshot()
	// Free now: n1 512 MiB, n2 1 GiB. Doubling web's two instances to
	// 1 GiB fits only with their own 512 MiB each given back.
	d := []app.CapDemand{{Group: "web", Label: "service web", Count: 2, CPU: 500, MemoryMB: 1024, DiskMB: 300}}
	if res := snap.fitJob("p--e--web", d, nil); !res.Fits {
		t.Fatalf("with the old instances given back it fits: %+v", res)
	}
	if res := snap.fitJob("p--e--other", d, nil); res.Fits {
		t.Fatalf("another job's instances are not given back: %+v", res)
	}
	// A rolling update first starts one new instance beside the old ones:
	// 1 GiB fits on n2 then. 1.5 GiB does not (n2 has 1 GiB with the old
	// instance still there), though the end state would.
	d = []app.CapDemand{{Group: "web", Label: "service web", Count: 1, CPU: 500, MemoryMB: 1024, DiskMB: 300, Peak: 1}}
	if res := snap.fitJob("p--e--web", d, nil); !res.Fits {
		t.Fatalf("rolling, 1 GiB: %+v", res)
	}
	d = []app.CapDemand{{Group: "web", Label: "service web", Count: 1, CPU: 500, MemoryMB: 1536, DiskMB: 300, Peak: 1}}
	res := snap.fitJob("p--e--web", d, nil)
	if res.Fits || !strings.Contains(res.Groups[0].Message, "while the old ones still run") {
		t.Fatalf("rolling, 1.5 GiB: %+v", res)
	}
	// A service with volumes stays on its nodes (and replaces in place).
	d = []app.CapDemand{{Group: "web", Count: 1, CPU: 100, MemoryMB: 1536, DiskMB: 300}}
	res = snap.fitJob("p--e--web", d, map[string]bool{"web": true})
	if !res.Fits || len(d[0].Nodes) != 2 {
		t.Fatalf("volumes: %+v %+v", res, d)
	}
	// A pool its autoscaling group grows: no warning.
	d = []app.CapDemand{{Group: "big", Pools: []string{"workers"}, Count: 3, CPU: 2000, MemoryMB: 2048, DiskMB: 300}}
	res = snap.fitJob("p--e--big", d, nil)
	if res.Fits || res.Groups[0].Grows != "wg" || len(res.Warnings()) != 0 {
		t.Fatalf("grows: %+v", res)
	}
	// Unless an instance is bigger than any node the pool has.
	d = []app.CapDemand{{Group: "huge", Pools: []string{"workers"}, Count: 1, CPU: 100, MemoryMB: 8192, DiskMB: 300}}
	if res = snap.fitJob("p--e--huge", d, nil); res.Groups[0].Grows != "" || len(res.Warnings()) != 1 {
		t.Fatalf("too big for the group: %+v", res)
	}
}

func TestCapacityViolations(t *testing.T) {
	res := app.FitResult{Groups: []app.GroupFit{{Group: "web", Count: 2, Placed: 1, Message: "service web: 1 of 2 instances do not fit"}}}
	grew := map[string]bool{"web": true}
	v := capacityViolations(nil, "production", &res, grew)
	if len(v.Deny) != 0 || len(v.Warn) != 1 || !strings.HasPrefix(v.Warn[0], "capacity: service web") {
		t.Fatalf("no policy: %+v", v)
	}
	ps := []app.Policy{{Name: "fit", Capacity: true, Environments: []string{"production"}}}
	if v := capacityViolations(ps, "production", &res, grew); len(v.Deny) != 1 || !strings.HasPrefix(v.Deny[0], "fit: capacity:") {
		t.Fatalf("deny: %+v", v)
	}
	// A change that adds nothing (an env change while a node is down) only warns.
	if v := capacityViolations(ps, "production", &res, nil); len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Fatalf("nothing grew: %+v", v)
	}
	if v := capacityViolations(ps, "staging", &res, grew); len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Fatalf("other environment: %+v", v)
	}
	ps[0].Mode = app.PolicyWarn
	if v := capacityViolations(ps, "production", &res, grew); len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Fatalf("warn mode: %+v", v)
	}
	if v := capacityViolations(ps, "production", nil, grew); len(v.Warn)+len(v.Deny) != 0 {
		t.Fatalf("unknown: %+v", v)
	}
	if err := (&app.Policy{Name: "fit", Capacity: true}).Validate(nil); err != nil {
		t.Fatalf("capacity alone is a rule: %v", err)
	}
}

func TestPoolCapacities(t *testing.T) {
	pools := poolCapacities(testCapSnapshot())
	if len(pools) != 2 || pools[0].Pool != "default" {
		t.Fatalf("pools: %+v", pools)
	}
	p := pools[0]
	if p.Nodes != 2 || p.CPU != 4000 || p.CPUUsed != 1500 || p.MemoryUsed != 2560 || p.MemoryPercent != 62.5 || p.Largest.Name != "n2" {
		t.Fatalf("default: %+v", p)
	}
	if pools[1].Grows != "wg" || pools[1].Reserved() != 0 {
		t.Fatalf("workers: %+v", pools[1])
	}
}

func TestAddPoolUse(t *testing.T) {
	snap := testCapSnapshot()
	snap.NodePools = map[string]string{"a": "default", "b": "default", "c": "workers"}
	snap.Jobs["p--e--jobs"] = []capAlloc{{Node: "a", Group: "worker"}, {Node: "c", Group: "worker"}}
	apps := []*app.App{
		{ID: "p--e--web", Services: []app.Service{{Name: "web"}}},
		// Preferred: some of it runs in the default pool.
		{ID: "p--e--jobs", Services: []app.Service{{Name: "worker", Placement: &app.Placement{Pool: "workers", Prefer: true}}}},
		nil,
	}
	dbs := []*app.Database{{ID: "p--e--pg", Placement: &app.Placement{Pool: "gone"}}}
	pools := addPoolUse(poolCapacities(snap), snap, apps, dbs)
	got := map[string][]poolUse{}
	var names []string
	for _, p := range pools {
		got[p.Pool], names = p.UsedBy, append(names, p.Pool)
	}
	if strings.Join(names, " ") != "default gone workers" {
		t.Fatalf("pools: %v", names)
	}
	want := map[string][]poolUse{
		"default": {{Kind: "app", ID: "p--e--jobs", Instances: 1}, {Kind: "app", ID: "p--e--web", Instances: 2}},
		"workers": {{Kind: "app", ID: "p--e--jobs", Instances: 1}},
		// Required, but no node has it.
		"gone": {{Kind: "database", ID: "p--e--pg", Requires: true}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("used by:\n got %+v\nwant %+v", got, want)
	}
}
