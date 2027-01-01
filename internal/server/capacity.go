package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Capacity (#793): before a save, whether the instances it asks for fit
// the free resources of their pools (app/capacity.go); on the Cluster
// page, what each pool has reserved and free with a 30-day trend and a
// forecast; the capacity_low alert and the capacity health check.
//
// The nodes and what their allocations reserve come from one node list
// and one allocation list (every namespace), cached 30 s like the device
// list (gpu.go). A save gives back what the app's or database's own
// instances hold: the new version replaces them (rolling); a canary or
// blue-green service keeps its old instances while the new ones start.
// A group with volumes stays on the node they live on. Nomad being away
// skips the check: it is advice, never in the way of a save, unless a
// guardrail policy's capacity rule refuses what does not fit.

const (
	capacityCacheTTL = 30 * time.Second
	// capacityLowPct: the capacity_low alert's default and the health
	// check's warning; capacityFailPct: the health check fails.
	capacityLowPct  = 85.0
	capacityFailPct = 95.0
	capacityTrend   = 30 * 24 * time.Hour
	capacityStep    = 6 * time.Hour
	// capacityReadFor bounds the Nomad reads; capacityFreshAfter: a check
	// that finds no room reads again only when the snapshot is older.
	capacityReadFor    = 5 * time.Second
	capacityFreshAfter = 5 * time.Second
)

type capacityCache struct {
	mu   sync.Mutex
	at   time.Time
	snap *capSnapshot
}

// capAlloc is what one running or pending allocation reserves.
type capAlloc struct {
	ID               string
	Node, Group      string
	CPU, MemoryMB    int64
	DiskMB           int64
	Devices          map[string]int // vendor/type/model → devices
	Namespace, JobID string
}

// capNode is a ready, eligible node: its capacity and what is free.
type capNode struct {
	app.CapNode
	TotalCPU, TotalMemoryMB, TotalDiskMB int64
}

type capSnapshot struct {
	Nodes []capNode
	// Jobs: allocations by job ID (namespace default: apps and databases).
	Jobs map[string][]capAlloc
	// Allocs: all of them, every namespace.
	Allocs []capAlloc
	// Pools: every pool with a node, ready or not.
	Pools map[string]int
	// NodePools: node ID → pool, every node.
	NodePools map[string]string
	// Grows: pool → an enabled autoscaling group below its max.
	Grows map[string]string
	// Groups: pool → its autoscaling groups.
	Groups map[string][]string
	// Biggest: pool → the largest capacity (CPU, memory) of one of its
	// ready nodes: what a new node of its autoscaling group is taken to
	// hold at most (its cloud's sizes are not known here).
	Biggest map[string][2]int64
	// Homes: the nodes new volumes may go to (nil: any).
	Homes []string
	at    time.Time
}

func devKey(vendor, typ, model string) string { return vendor + "/" + typ + "/" + model }

// capacitySnapshot reads the nodes and allocations (fresh: unless read
// in the last capacityFreshAfter, else at most capacityCacheTTL old). The
// reads run outside the lock and within capacityReadFor: a slow Nomad
// holds up one caller, never the others' cached answers.
func (s *Server) capacitySnapshot(ctx context.Context, fresh bool) (*capSnapshot, error) {
	s.capacity.mu.Lock()
	snap, at := s.capacity.snap, s.capacity.at
	s.capacity.mu.Unlock()
	if snap != nil && time.Since(at) < capacityCacheTTL && (!fresh || time.Since(at) < capacityFreshAfter) {
		return snap, nil
	}
	ctx, cancel := context.WithTimeout(ctx, capacityReadFor)
	defer cancel()
	snap, err := s.readCapacity(ctx)
	if err != nil {
		return nil, err
	}
	s.capacity.mu.Lock()
	if snap.at.After(s.capacity.at) {
		s.capacity.snap, s.capacity.at = snap, snap.at
	}
	s.capacity.mu.Unlock()
	return snap, nil
}

// readCapacity reads the node list and the allocation list.
func (s *Server) readCapacity(ctx context.Context) (*capSnapshot, error) {
	stubs, _, err := s.nomad.Nodes().List((&api.QueryOptions{AllowStale: true, Params: map[string]string{"resources": "true"}}).WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("nomad nodes: %w", err)
	}
	allocs, _, err := s.nomad.Allocations().List((&api.QueryOptions{
		AllowStale: true, Namespace: "*", Params: map[string]string{"resources": "true"},
		Filter: `DesiredStatus == "run" and (ClientStatus == "pending" or ClientStatus == "running")`,
	}).WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("nomad allocations: %w", err)
	}
	snap := &capSnapshot{Jobs: map[string][]capAlloc{}, Pools: map[string]int{}, NodePools: map[string]string{}, Grows: map[string]string{}, Groups: map[string][]string{},
		Biggest: map[string][2]int64{}, at: time.Now()}
	used := map[string]*capAlloc{} // per node
	for _, a := range allocs {
		if a.DesiredStatus != "run" || a.ClientStatus != "running" && a.ClientStatus != "pending" || a.AllocatedResources == nil {
			continue
		}
		c := capAlloc{ID: a.ID, Node: a.NodeID, Group: a.TaskGroup, DiskMB: a.AllocatedResources.Shared.DiskMB, Namespace: a.Namespace, JobID: a.JobID}
		for _, t := range heldTasks(a) {
			if t == nil {
				continue
			}
			c.CPU += t.Cpu.CpuShares
			c.MemoryMB += t.Memory.MemoryMB
			for _, d := range t.Devices {
				if d == nil {
					continue
				}
				if c.Devices == nil {
					c.Devices = map[string]int{}
				}
				c.Devices[devKey(d.Vendor, d.Type, d.Name)] += len(d.DeviceIDs)
			}
		}
		snap.Allocs = append(snap.Allocs, c)
		u := used[a.NodeID]
		if u == nil {
			u = &capAlloc{Devices: map[string]int{}}
			used[a.NodeID] = u
		}
		u.CPU, u.MemoryMB, u.DiskMB = u.CPU+c.CPU, u.MemoryMB+c.MemoryMB, u.DiskMB+c.DiskMB
		for k, n := range c.Devices {
			u.Devices[k] += n
		}
		if a.Namespace == "default" || a.Namespace == "" {
			snap.Jobs[a.JobID] = append(snap.Jobs[a.JobID], c)
		}
	}
	for _, st := range stubs {
		pool := cmp.Or(st.NodePool, app.DefaultPool)
		snap.Pools[pool] += 0
		snap.NodePools[st.ID] = pool
		if st.Status != "ready" || st.SchedulingEligibility != "eligible" || st.Drain || st.NodeResources == nil {
			continue
		}
		snap.Pools[pool]++
		nr := st.NodeResources
		n := capNode{CapNode: app.CapNode{ID: st.ID, Name: st.Name, Pool: pool},
			TotalCPU: nr.Cpu.CpuShares, TotalMemoryMB: nr.Memory.MemoryMB, TotalDiskMB: nr.Disk.DiskMB}
		if rr := st.ReservedResources; rr != nil {
			n.TotalCPU -= int64(rr.Cpu.CpuShares)
			n.TotalMemoryMB -= int64(rr.Memory.MemoryMB)
			n.TotalDiskMB -= int64(rr.Disk.DiskMB)
		}
		u := used[st.ID]
		if u == nil {
			u = &capAlloc{}
		}
		n.CPU, n.MemoryMB, n.DiskMB = n.TotalCPU-u.CPU, n.TotalMemoryMB-u.MemoryMB, n.TotalDiskMB-u.DiskMB
		if b := snap.Biggest[pool]; n.TotalMemoryMB > b[1] || n.TotalMemoryMB == b[1] && n.TotalCPU > b[0] {
			snap.Biggest[pool] = [2]int64{n.TotalCPU, n.TotalMemoryMB}
		}
		for _, d := range devicesOf(nr) {
			if d.Type != app.GPUDeviceType {
				continue
			}
			n.GPUs = append(n.GPUs, app.CapGPU{Vendor: d.Vendor, Type: d.Type, Model: d.Model, Free: d.Healthy - u.Devices[devKey(d.Vendor, d.Type, d.Model)]})
		}
		snap.Nodes = append(snap.Nodes, n)
	}
	if no := s.autoscaledNodes().noVolumes; len(no) > 0 {
		snap.Homes = []string{""} // never empty: that would mean any node
		for _, n := range snap.Nodes {
			if !no[n.ID] {
				snap.Homes = append(snap.Homes, n.ID)
			}
		}
	}
	sort.Slice(snap.Nodes, func(i, j int) bool { return snap.Nodes[i].Name < snap.Nodes[j].Name })
	if gs, err := s.store.ListGroups(); err == nil {
		for _, g := range gs {
			snap.Groups[g.NodePool] = append(snap.Groups[g.NodePool], g.Name)
			if g.Enabled && groupRoom(g, stubs) && snap.Grows[g.NodePool] == "" {
				snap.Grows[g.NodePool] = g.Name
			}
		}
	}
	return snap, nil
}

// groupRoom: the group may add a node (fewer servers it made than its max).
func groupRoom(g *store.ScalingGroup, stubs []*api.NodeListStub) bool {
	n := 0
	for _, st := range stubs {
		if cmp.Or(st.NodePool, app.DefaultPool) == g.NodePool && !nodeDown(st.Status) && madeName(g.Name, st.Name) {
			n++
		}
	}
	return n < g.Max
}

// grows names the autoscaling group that adds a node for d in pool: one
// that can still grow, when the pool's biggest node could hold an
// instance (a pool without a ready node: trusted).
func (snap *capSnapshot) grows(pool string, d app.CapDemand) string {
	g := snap.Grows[pool]
	if b, ok := snap.Biggest[pool]; g != "" && ok && (int64(d.CPU) > b[0] || int64(d.MemoryMB) > b[1]) {
		return ""
	}
	return g
}

// nodesFor are the ready nodes' free resources with the job's own
// allocations given back (back) or still held.
func (snap *capSnapshot) nodesFor(job string, back bool) []app.CapNode {
	nodes := make([]app.CapNode, len(snap.Nodes))
	idx := map[string]int{}
	for i, n := range snap.Nodes {
		nodes[i] = n.CapNode
		nodes[i].GPUs = slices.Clone(n.GPUs)
		idx[n.ID] = i
	}
	if !back {
		return nodes
	}
	for _, a := range snap.Jobs[job] {
		i, ok := idx[a.Node]
		if !ok {
			continue
		}
		n := &nodes[i]
		n.CPU, n.MemoryMB, n.DiskMB = n.CPU+a.CPU, n.MemoryMB+a.MemoryMB, n.DiskMB+a.DiskMB
		for g := range n.GPUs {
			n.GPUs[g].Free += a.Devices[devKey(n.GPUs[g].Vendor, n.GPUs[g].Type, n.GPUs[g].Model)]
		}
	}
	return nodes
}

// fitJob places a job's demands the way a deploy proceeds: first the new
// instances Nomad starts beside the old ones (Peak: a rolling update's or
// a canary's first one, blue-green's whole set) with the old ones still
// held, then every instance with the job's own allocations given back
// (the old version is gone by the end). A group in volumes stays on the
// nodes its instances run on now. A group fits when both steps fit.
func (snap *capSnapshot) fitJob(job string, demands []app.CapDemand, volumes map[string]bool) app.FitResult {
	on := map[string][]string{}
	for _, a := range snap.Jobs[job] {
		if !slices.Contains(on[a.Group], a.Node) {
			on[a.Group] = append(on[a.Group], a.Node)
		}
	}
	for i := range demands {
		if volumes[demands[i].Group] {
			demands[i].Nodes = snap.Homes
			if len(on[demands[i].Group]) > 0 {
				demands[i].Nodes = on[demands[i].Group]
			}
		}
	}
	res := app.Fit(snap.nodesFor(job, true), demands)
	res.SetGrows(snap.grows, demands)
	var peak []app.CapDemand
	var at []int
	for i, d := range demands {
		if d.Peak > 0 && len(on[d.Group]) > 0 && res.Groups[i].Fits() {
			p := d
			p.Count, p.Peak = min(d.Peak, d.Count), 0
			p.Label += " (the new version's first instances, while the old ones still run)"
			peak, at = append(peak, p), append(at, i)
		}
	}
	if len(peak) > 0 {
		pr := app.Fit(snap.nodesFor(job, false), peak)
		pr.SetGrows(snap.grows, peak)
		for k, g := range pr.Groups {
			if !g.Fits() {
				res.Groups[at[k]], res.Fits = g, false
			}
		}
	}
	return res
}

// fitApp: how a's instances fit (nil: Nomad could not be read).
func (s *Server) fitApp(ctx context.Context, a *app.App) (*app.FitResult, []app.CapDemand) {
	snap, err := s.capacitySnapshot(ctx, false)
	if err != nil {
		slog.Debug("capacity: snapshot", "err", err)
		return nil, nil
	}
	vols := map[string]bool{}
	for _, sv := range a.Services {
		if sv.NodeVolumes() {
			vols[sv.Name] = true
		}
	}
	s.setGlobalNodes(a)
	res := snap.fitJob(a.ID, app.AppDemands(a), vols)
	if len(res.Warnings()) > 0 {
		// A node or room that appeared a moment ago? Read again once.
		if snap, err = s.capacitySnapshot(ctx, true); err == nil {
			res = snap.fitJob(a.ID, app.AppDemands(a), vols)
		}
	}
	return &res, app.AppDemands(a)
}

// fitDB: how a database's servers fit (nil: Nomad could not be read).
func (s *Server) fitDB(ctx context.Context, d *app.Database) (*app.FitResult, []app.CapDemand) {
	snap, err := s.capacitySnapshot(ctx, false)
	if err != nil {
		slog.Debug("capacity: snapshot", "err", err)
		return nil, nil
	}
	vols := map[string]bool{}
	for i := range d.Members() {
		vols[app.MemberGroup(i)] = true
	}
	res := snap.fitJob(d.ID, app.DBDemands(d), vols)
	if len(res.Warnings()) > 0 {
		if snap, err = s.capacitySnapshot(ctx, true); err == nil {
			res = snap.fitJob(d.ID, app.DBDemands(d), vols)
		}
	}
	return &res, app.DBDemands(d)
}

// capacityPolicies are the policies with the capacity rule that cover env.
func capacityPolicies(ps []app.Policy, env string) []*app.Policy {
	var out []*app.Policy
	for i := range ps {
		if ps[i].Capacity && ps[i].AppliesTo(env) {
			out = append(out, &ps[i])
		}
	}
	return out
}

// capacityViolations: what does not fit is a warning; a deny capacity
// rule refuses it for the groups the change grows (grew), so a save that
// adds nothing (an env change while a node is down) still goes through.
func capacityViolations(ps []app.Policy, env string, res *app.FitResult, grew map[string]bool) app.Violations {
	var v app.Violations
	if res == nil {
		return v
	}
	deny := ""
	for _, p := range capacityPolicies(ps, env) {
		if !p.Warns() {
			deny = p.Name
			break
		}
	}
	for _, g := range res.Groups {
		if g.Fits() || g.Grows != "" {
			continue
		}
		if deny != "" && grew[g.Group] {
			v.Deny = append(v.Deny, deny+": capacity: "+g.Message)
		} else {
			v.Warn = append(v.Warn, "capacity: "+g.Message)
		}
	}
	return v
}

// appCapacity: the capacity violations of saving a over old (nil: new).
func (s *Server) appCapacity(ctx context.Context, ps []app.Policy, a, old *app.App) app.Violations {
	res, demands := s.fitApp(ctx, a)
	var was []app.CapDemand
	if old != nil {
		was = app.AppDemands(old)
	}
	return capacityViolations(ps, a.Environment, res, app.Grew(was, demands))
}

// dbCapacity: the capacity violations of saving d over old (nil: new).
func (s *Server) dbCapacity(ctx context.Context, ps []app.Policy, d, old *app.Database) app.Violations {
	res, demands := s.fitDB(ctx, d)
	var was []app.CapDemand
	if old != nil {
		was = app.DBDemands(old)
	}
	return capacityViolations(ps, d.Environment, res, app.Grew(was, demands))
}

// fitAppRoute: POST /api/apps/{name}/fit with the app as for PUT (a dry
// run of the capacity check alone, for the form before saving): how its
// instances fit, and the warnings a save would give.
func (s *Server) fitAppRoute(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var a app.App
	var present map[string]json.RawMessage
	if err := json.Unmarshal(body, &a); err != nil {
		httpErr(w, 400, err)
		return
	}
	json.Unmarshal(body, &present)
	var rawSvcs []map[string]json.RawMessage
	json.Unmarshal(present["services"], &rawSvcs)
	for i := range a.Services {
		if i < len(rawSvcs) && rawSvcs[i]["count"] == nil {
			a.Services[i].Count = -1 // default, see App.Defaults
		}
	}
	a.ID = r.PathValue("name")
	a.Normalize()
	old, err := s.store.Get(a.ID)
	switch {
	case err == nil:
		a.Name, a.Project, a.Environment = old.Name, old.Project, old.Environment
		if len(a.Services) == 0 {
			a.Services = old.Services
		}
	case errors.Is(err, store.ErrNotFound):
		old = nil
		var p, e, n string
		json.Unmarshal(present["project"], &p)
		json.Unmarshal(present["environment"], &e)
		json.Unmarshal(present["name"], &n)
		if a.Project, a.Environment, a.Name, err = s.newID(a.ID, p, e, n); err != nil {
			httpErr(w, 422, err)
			return
		}
	default:
		httpErr(w, 500, err)
		return
	}
	// The platform's state of the stored app, as putApp keeps it: what
	// sleeps, is paused, waits for a restore, the schedule entry in force.
	a.KeepSleep(old)
	a.KeepPause(old)
	a.Scheduled, a.Restoring, a.Filling, a.VolumeMove = nil, nil, nil, nil
	if old != nil {
		a.Scheduled, a.Restoring, a.Filling, a.VolumeMove = old.Scheduled, old.Restoring, old.Filling, old.VolumeMove
	}
	a.Defaults()
	a.DefaultVolumeStorage(old, s.sharedUsable)
	a.ApplySchedule(time.Now().UTC())
	if err := a.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	// Only pools the app may use: as a save would refuse it.
	ps, err := s.policiesFor(a.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := appViolations(ps, &a).Error(); err != nil {
		httpErr(w, 422, err)
		return
	}
	var pls []*app.Placement
	for _, sv := range a.Services {
		pls = append(pls, sv.Placement)
	}
	if err := s.checkPools(pls...); err != nil {
		httpErr(w, 422, err)
		return
	}
	res, demands := s.fitApp(r.Context(), &a)
	if res == nil {
		httpErr(w, 502, fmt.Errorf("capacity: the nodes could not be read from Nomad"))
		return
	}
	var was []app.CapDemand
	if old != nil {
		was = app.AppDemands(old)
	}
	v := capacityViolations(ps, a.Environment, res, app.Grew(was, demands))
	writeJSON(w, map[string]any{"fits": res.Fits, "groups": res.Groups, "warnings": orEmpty(v.Warn), "deny": orEmpty(v.Deny)})
}

// ---------- the Cluster page's Node pools card ----------

type poolCapacity struct {
	Pool          string  `json:"pool"`
	Nodes         int     `json:"nodes"` // ready, eligible
	CPU           int64   `json:"cpu"`   // MHz schedulable
	CPUUsed       int64   `json:"cpu_reserved"`
	MemoryMB      int64   `json:"memory_mb"`
	MemoryUsed    int64   `json:"memory_reserved_mb"`
	DiskMB        int64   `json:"disk_mb"`
	DiskUsed      int64   `json:"disk_reserved_mb"`
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryPercent float64 `json:"memory_percent"`
	DiskPercent   float64 `json:"disk_percent"`
	// Largest: the node with the most free memory.
	Largest *app.CapNode `json:"largest_free_node,omitempty"`
	Groups  []string     `json:"autoscaling_groups,omitempty"`
	Grows   string       `json:"grows,omitempty"` // a group that can still add nodes
	// Trend: reserved CPU and memory (percent) over 30 days.
	Trend      []series `json:"trend,omitempty"`
	TrendError string   `json:"trend_error,omitempty"`
	// FullInDays: when CPU or memory reaches 100% at the trend's growth
	// (nil: not growing, or not enough history).
	FullInDays *int   `json:"full_in_days,omitempty"`
	FullOf     string `json:"full_of,omitempty"` // cpu | memory
	// UsedBy: the apps and databases of the pool (pooluse.go).
	UsedBy []poolUse `json:"used_by,omitempty"`
}

// Reserved is the higher of the CPU and memory reservation (percent).
func (p poolCapacity) Reserved() float64 { return max(p.CPUPercent, p.MemoryPercent) }

func capPct(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round(1000*float64(used)/float64(total)) / 10
}

// poolCapacities sums the snapshot per pool (pools without a ready node
// but with nodes or an autoscaling group included).
func poolCapacities(snap *capSnapshot) []poolCapacity {
	by := map[string]*poolCapacity{}
	get := func(p string) *poolCapacity {
		if by[p] == nil {
			by[p] = &poolCapacity{Pool: p}
		}
		return by[p]
	}
	for p := range snap.Pools {
		get(p)
	}
	for p := range snap.Groups {
		get(p).Groups = snap.Groups[p]
	}
	for _, n := range snap.Nodes {
		pc := get(n.Pool)
		pc.Nodes++
		pc.CPU += n.TotalCPU
		pc.CPUUsed += n.TotalCPU - n.CPU
		pc.MemoryMB += n.TotalMemoryMB
		pc.MemoryUsed += n.TotalMemoryMB - n.MemoryMB
		pc.DiskMB += n.TotalDiskMB
		pc.DiskUsed += n.TotalDiskMB - n.DiskMB
		if l := pc.Largest; l == nil || n.MemoryMB > l.MemoryMB || n.MemoryMB == l.MemoryMB && n.CPU > l.CPU {
			c := n.CapNode
			c.GPUs = nil
			pc.Largest = &c
		}
	}
	out := make([]poolCapacity, 0, len(by))
	for _, pc := range by {
		pc.CPUPercent, pc.MemoryPercent, pc.DiskPercent = capPct(pc.CPUUsed, pc.CPU), capPct(pc.MemoryUsed, pc.MemoryMB), capPct(pc.DiskUsed, pc.DiskMB)
		pc.Grows = snap.Grows[pc.Pool]
		out = append(out, *pc)
	}
	sortPools(out)
	return out
}

// sortPools: the default pool first, then by name.
func sortPools(out []poolCapacity) {
	slices.SortFunc(out, func(a, b poolCapacity) int {
		if (a.Pool == app.DefaultPool) != (b.Pool == app.DefaultPool) {
			if a.Pool == app.DefaultPool {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Pool, b.Pool)
	})
}

// capacityTrendQueries: reserved CPU and memory per pool (percent), from
// the Nomad client metrics the autoscaler's Prometheus scrapes. Gauges
// keep old series when a node's status label changes: max per host first.
func capacityTrendQueries() map[string]string {
	q := func(m string) string {
		a := fmt.Sprintf(`sum by (node_pool) (max by (host, node_pool) (nomad_client_allocated_%s))`, m)
		u := fmt.Sprintf(`sum by (node_pool) (max by (host, node_pool) (nomad_client_unallocated_%s))`, m)
		return fmt.Sprintf(`100 * %s / (%s + %s)`, a, a, u)
	}
	return map[string]string{"cpu": q("cpu"), "memory": q("memory")}
}

// addTrends fills the pools' trends and forecasts (errors per pool).
func (s *Server) addTrends(ctx context.Context, pools []poolCapacity) {
	prom, err := s.prometheus()
	if err != nil {
		for i := range pools {
			pools[i].TrendError = "the trend needs the Prometheus of app autoscaling"
		}
		return
	}
	end := time.Now().Truncate(time.Second)
	start := end.Add(-capacityTrend)
	got := map[string]map[string][][2]float64{} // pool → cpu|memory → points
	var errs []string
	for _, kind := range []string{"cpu", "memory"} {
		res, err := promRange(ctx, prom, capacityTrendQueries()[kind], start, end, capacityStep)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		for _, m := range res {
			p := cmp.Or(m.Metric["node_pool"], app.DefaultPool)
			if got[p] == nil {
				got[p] = map[string][][2]float64{}
			}
			got[p][kind] = m.Points
		}
	}
	for i := range pools {
		pc := &pools[i]
		if len(errs) > 0 {
			pc.TrendError = truncate(strings.Join(errs, "; "), 300)
		}
		for _, kind := range []string{"cpu", "memory"} {
			pts := got[pc.Pool][kind]
			if len(pts) == 0 {
				continue
			}
			pc.Trend = append(pc.Trend, series{Name: kind, Points: pts})
			if d, ok := app.FullInDays(pts, end); ok && (pc.FullInDays == nil || d < *pc.FullInDays) {
				pc.FullInDays, pc.FullOf = &d, kind
			}
		}
	}
}

// getCapacity: GET /api/cluster/capacity[?trend=false] (admin).
func (s *Server) getCapacity(w http.ResponseWriter, r *http.Request) {
	snap, err := s.capacitySnapshot(r.Context(), r.URL.Query().Get("refresh") == "true")
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	ids, err := s.store.List()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	dbs, err := s.store.ListDBs()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	pools := addPoolUse(poolCapacities(snap), snap, s.store.GetSpecs(ids), s.store.GetDBs(dbs))
	if r.URL.Query().Get("trend") != "false" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		s.addTrends(ctx, pools)
	}
	writeJSON(w, map[string]any{"pools": pools, "low_percent": capacityLowPct})
}

// ---------- the capacity_low alert and the capacity health check ----------

// capacityObservations: each pool's reservation (the higher of CPU and
// memory); a pool an autoscaling group still grows is left out.
func (s *Server) capacityObservations() ([]observation, error) {
	snap, err := s.capacitySnapshot(context.Background(), false)
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, pc := range poolCapacities(snap) {
		if pc.Nodes == 0 || pc.Grows != "" {
			continue
		}
		pc := pc
		out = append(out, observation{kind: "capacity_low", target: pc.Pool, name: "pool " + pc.Pool, value: pc.Reserved(), detail: func(th float64) string {
			return fmt.Sprintf("pool %s has %.0f%% of its CPU and %.0f%% of its memory reserved (alert at %g%%); add a node or an autoscaling group, or lower reservations (right-sizing)",
				pc.Pool, pc.CPUPercent, pc.MemoryPercent, th)
		}})
	}
	return out, nil
}

// checkCapacity: pools whose reservations near their capacity.
func (s *Server) checkCapacity(ctx context.Context) healthCheck {
	const id, cat, title = "capacity", "cluster", "Pool capacity"
	snap, err := s.capacitySnapshot(ctx, false)
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/cluster#capacity"}
	var full []string
	for _, pc := range poolCapacities(snap) {
		if pc.Nodes == 0 || pc.Grows != "" {
			continue
		}
		r := pc.Reserved()
		switch {
		case r >= capacityFailPct:
			c.Status = "fail"
		case r >= capacityLowPct:
			c.Status = worse(c.Status, "warn")
		default:
			continue
		}
		full = append(full, fmt.Sprintf("%s: CPU %.0f%%, memory %.0f%% reserved", pc.Pool, pc.CPUPercent, pc.MemoryPercent))
	}
	if len(full) == 0 {
		c.Finding = fmt.Sprintf("every pool has room (under %.0f%% of CPU and memory reserved, or an autoscaling group grows it)", capacityLowPct)
		return c
	}
	c.Items = full
	c.Finding = fmt.Sprintf("%d pool(s) have %.0f%% or more of their CPU or memory reserved: new deploys may not be placed", len(full), capacityLowPct)
	c.Hint = "Add a node to the pool (Cluster page) or an autoscaling group for it, or lower the reservations (right-sizing)."
	return c
}

// heldTasks are an allocation's tasks that hold resources: one that has ended
// (an init task) gave them back to the allocation, as Nomad counts it.
func heldTasks(a *api.AllocationListStub) []*api.AllocatedTaskResources {
	var out []*api.AllocatedTaskResources
	for name, t := range a.AllocatedResources.Tasks {
		if st := a.TaskStates[name]; t != nil && (st == nil || st.State != "dead") {
			out = append(out, t)
		}
	}
	return out
}
