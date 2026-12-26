package app

import (
	"strings"
	"testing"
	"time"
)

func capNodes() []CapNode {
	return []CapNode{
		{ID: "a", Name: "n1", Pool: "default", CPU: 2000, MemoryMB: 1024, DiskMB: 10000},
		{ID: "b", Name: "n2", Pool: "default", CPU: 1000, MemoryMB: 512, DiskMB: 10000},
		{ID: "c", Name: "g1", Pool: "gpu", CPU: 4000, MemoryMB: 8192, DiskMB: 50000,
			GPUs: []CapGPU{{Vendor: "nvidia", Type: "gpu", Model: "A100", Free: 1}}},
	}
}

func TestFitPlacesAndReportsShort(t *testing.T) {
	nodes := capNodes()
	// Three 512 MiB instances: n1 takes two, n2 one.
	res := Fit(nodes, []CapDemand{{Group: "web", Label: "service web", Count: 3, CPU: 100, MemoryMB: 512, DiskMB: 300}})
	if !res.Fits || res.Groups[0].Placed != 3 {
		t.Fatalf("3 x 512 MiB should fit: %+v", res)
	}
	if nodes[0].MemoryMB != 1024 {
		t.Fatal("Fit changed the caller's nodes")
	}
	// Five do not: two short, needing 1 GiB more memory.
	res = Fit(nodes, []CapDemand{{Group: "web", Label: "service web", Count: 5, CPU: 100, MemoryMB: 512, DiskMB: 300}})
	g := res.Groups[0]
	if res.Fits || g.Placed != 3 || g.ShortMemoryMB != 1024 || g.ShortCPU != 0 {
		t.Fatalf("5 x 512 MiB: %+v", g)
	}
	if g.Largest == nil || g.Largest.Name != "n1" {
		t.Fatalf("largest free node: %+v", g.Largest)
	}
	for _, want := range []string{"service web: 2 of 5 instances do not fit in pool default", "needs 1 GiB more memory", "largest free node (n1) has 2000 MHz CPU, 1 GiB memory"} {
		if !strings.Contains(g.Message, want) {
			t.Errorf("message %q lacks %q", g.Message, want)
		}
	}
	if w := res.Warnings(); len(w) != 1 {
		t.Fatalf("warnings: %v", w)
	}
}

func TestFitFragmented(t *testing.T) {
	// 1.5 GiB free in total but no node has 768 MiB twice.
	res := Fit(capNodes(), []CapDemand{{Group: "w", Count: 2, CPU: 10, MemoryMB: 768, DiskMB: 300}})
	g := res.Groups[0]
	if g.Placed != 1 || !strings.Contains(g.Message, "split over nodes") {
		t.Fatalf("fragmented: %+v", g)
	}
}

func TestFitLargestFirstAndPreferredPool(t *testing.T) {
	// The big group is placed first even when listed second.
	res := Fit(capNodes(), []CapDemand{
		{Group: "small", Count: 1, CPU: 10, MemoryMB: 512, DiskMB: 300},
		{Group: "big", Count: 1, CPU: 10, MemoryMB: 1024, DiskMB: 300},
	})
	if !res.Fits {
		t.Fatalf("both fit when the big one goes first: %+v", res)
	}
	// A preferred pool falls back to the default one.
	res = Fit(capNodes(), []CapDemand{{Group: "w", Pools: []string{"gpu", "default"}, Count: 3, CPU: 3000, MemoryMB: 512, DiskMB: 300}})
	if res.Groups[0].Placed != 1 || res.Groups[0].Pool != "gpu" {
		t.Fatalf("preferred: %+v", res.Groups[0])
	}
	res = Fit(capNodes(), []CapDemand{{Group: "w", Pools: []string{"gpu", "default"}, Count: 2, CPU: 1500, MemoryMB: 512, DiskMB: 300}})
	if !res.Fits {
		t.Fatalf("preferred with fallback: %+v", res.Groups[0])
	}
}

func TestFitGPUAndDisk(t *testing.T) {
	gpu := &GPU{Count: 1, Vendor: "nvidia"}
	res := Fit(capNodes(), []CapDemand{{Group: "ml", Pools: []string{"gpu"}, Count: 2, CPU: 100, MemoryMB: 1024, DiskMB: 300, GPU: gpu}})
	if res.Groups[0].Placed != 1 || !strings.Contains(res.Groups[0].Message, "1 GPU") {
		t.Fatalf("one free GPU: %+v", res.Groups[0])
	}
	res = Fit(capNodes(), []CapDemand{{Group: "w", Count: 1, CPU: 10, MemoryMB: 10, DiskMB: 20000}})
	if res.Fits || res.Groups[0].ShortDiskMB != 0 || !strings.Contains(res.Groups[0].Message, "split over nodes") {
		t.Fatalf("disk: %+v", res.Groups[0])
	}
}

func TestFitNoNodeAndVolumesAndGlobal(t *testing.T) {
	res := Fit(capNodes(), []CapDemand{{Group: "w", Label: "service w", Pools: []string{"edge"}, Count: 1, CPU: 10, MemoryMB: 10}})
	if res.Fits || !strings.Contains(res.Groups[0].Message, "no ready, eligible node in pool edge") {
		t.Fatalf("no node: %+v", res.Groups[0])
	}
	// Bound to n2 by its volume: n1's room does not help.
	res = Fit(capNodes(), []CapDemand{{Group: "db", Count: 1, CPU: 10, MemoryMB: 768, Nodes: []string{"b"}}})
	if res.Fits || res.Groups[0].Largest.Name != "n2" || !strings.Contains(res.Groups[0].Message, "on the node with its volumes") {
		t.Fatalf("volume node: %+v", res.Groups[0])
	}
	// Global: one per node of the pool; n2 has no room for 768 MiB.
	res = Fit(capNodes(), []CapDemand{{Group: "agent", Global: true, CPU: 10, MemoryMB: 768}})
	if g := res.Groups[0]; g.Count != 2 || g.Placed != 1 {
		t.Fatalf("global: %+v", g)
	}
	// A global service in a pool without a node does not fit.
	res = Fit(capNodes(), []CapDemand{{Group: "agent", Label: "service agent", Pools: []string{"edge"}, Global: true, CPU: 10, MemoryMB: 10}})
	if res.Fits || !strings.Contains(res.Groups[0].Message, "no ready, eligible node in pool edge") {
		t.Fatalf("global without nodes: %+v", res.Groups[0])
	}
}

func TestFitGrows(t *testing.T) {
	d := []CapDemand{{Group: "w", Count: 5, CPU: 10, MemoryMB: 512, DiskMB: 300}}
	res := Fit(capNodes(), d)
	res.SetGrows(func(pool string, _ CapDemand) string { return map[string]string{"default": "workers"}[pool] }, d)
	if len(res.Warnings()) != 0 || res.Groups[0].Grows != "workers" || !strings.Contains(res.Groups[0].Message, "autoscaling group workers adds nodes") {
		t.Fatalf("grows: %+v", res.Groups[0])
	}
}

func TestAppAndDBDemands(t *testing.T) {
	a := &App{Services: []Service{
		{Name: "web", Count: 2, CPU: 200, MemoryMB: 256, Sidecars: []Sidecar{{Name: "proxy", CPU: 50, MemoryMB: 64}}},
		{Name: "idle", Count: 0, CPU: 100, MemoryMB: 128},
		{Name: "ml", Count: 1, CPU: 100, MemoryMB: 128, DiskMB: 2000, Placement: &Placement{Pool: "gpu", Prefer: true}},
	}}
	ds := AppDemands(a)
	if len(ds) != 2 || ds[0].CPU != 250 || ds[0].MemoryMB != 320 || ds[0].DiskMB != DefaultDiskMB || ds[1].DiskMB != 2000 ||
		strings.Join(ds[1].Pools, ",") != "gpu,default" {
		t.Fatalf("app demands: %+v", ds)
	}
	if ds[0].Peak != 1 {
		t.Fatalf("a rolling update starts one new instance first: %+v", ds[0])
	}
	// Asleep, restoring or off by schedule: none; a schedule count wins.
	a.Sleeping = map[string]time.Time{"web": {}}
	if ds := AppDemands(a); len(ds) != 1 || ds[0].Group != "ml" {
		t.Fatalf("asleep: %+v", ds)
	}
	a.Sleeping = nil
	a.Scheduled = map[string]Scheduled{"web": {}, "ml": {Count: 3}}
	if ds := AppDemands(a); len(ds) != 1 || ds[0].Count != 3 {
		t.Fatalf("scheduled: %+v", ds)
	}
	a.Scheduled = nil
	a.Services[0].Deploy = &DeployStrategy{Strategy: StrategyBlueGreen}
	a.Services[0].Volumes = nil
	if ds := AppDemands(a); ds[0].Peak != 2 {
		t.Fatalf("blue-green starts the whole new set: %+v", ds[0])
	}
	a.Services[0].Volumes = []Volume{{Name: "data", Path: "/data"}}
	if ds := AppDemands(a); ds[0].Peak != 0 {
		t.Fatalf("a service with volumes replaces in place: %+v", ds[0])
	}
	a.Paused = &Pause{}
	if AppDemands(a) != nil {
		t.Fatal("a paused app asks for nothing")
	}
	db := &Database{Kind: "postgres", CPU: 500, MemoryMB: 1024, Replicas: 1, Pooler: &DBPooler{}}
	dd := DBDemands(db)
	if len(dd) != 3 || dd[1].Group != "db-1" || dd[1].MemoryMB != 1024+64 || dd[2].Group != "pool" || dd[2].MemoryMB != PoolerMemoryMB {
		t.Fatalf("db demands: %+v", dd)
	}
}

func TestFullInDays(t *testing.T) {
	now := time.Unix(30*86400, 0)
	var pts [][2]float64
	for d := 0; d <= 30; d++ { // 40% → 70% over 30 days: 1 point a day
		pts = append(pts, [2]float64{float64(d * 86400), 40 + float64(d)})
	}
	if d, ok := FullInDays(pts, now); !ok || d != 30 {
		t.Fatalf("full in %d days (%v), want 30", d, ok)
	}
	flat := [][2]float64{{0, 50}, {86400, 50}, {3 * 86400, 50}}
	if _, ok := FullInDays(flat, now); ok {
		t.Fatal("a flat trend has no forecast")
	}
	if _, ok := FullInDays(pts[:2], now); ok {
		t.Fatal("too little history")
	}
}

func TestGrew(t *testing.T) {
	before := []CapDemand{{Group: "web", Count: 2, CPU: 100, MemoryMB: 256, Pools: []string{"default"}}}
	same := []CapDemand{{Group: "web", Count: 2, CPU: 100, MemoryMB: 256, Pools: []string{"default"}}}
	if g := Grew(before, same); len(g) != 0 {
		t.Fatalf("same: %v", g)
	}
	less := []CapDemand{{Group: "web", Count: 1, CPU: 100, MemoryMB: 128, Pools: []string{"default"}}}
	if g := Grew(before, less); len(g) != 0 {
		t.Fatalf("less: %v", g)
	}
	more := []CapDemand{{Group: "web", Count: 3, CPU: 100, MemoryMB: 256, Pools: []string{"default"}}, {Group: "worker", Count: 1}}
	if g := Grew(before, more); !g["web"] || !g["worker"] {
		t.Fatalf("more: %v", g)
	}
}

func TestFmtMB(t *testing.T) {
	for mb, want := range map[int64]string{512: "512 MiB", 1024: "1 GiB", 1536: "1.5 GiB", 2048: "2 GiB"} {
		if got := FmtMB(mb); got != want {
			t.Errorf("FmtMB(%d) = %q, want %q", mb, got, want)
		}
	}
}
