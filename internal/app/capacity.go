package app

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Capacity check before deploys (#793): whether the instances a save asks
// for fit the free resources of the ready, eligible nodes of their pools.
// The server (server/capacity.go) reads the nodes and what their
// allocations reserve, gives back what the app's or database's own
// instances hold (the new version replaces them), and Fit places every
// instance like a scheduler would: each on the node of its pool with the
// most free memory that has room. What does not fit becomes a warning (a
// guardrail policy's capacity rule may refuse it), never a guess about
// what Nomad will do: spread, affinities and Nomad's own bin packing may
// place differently, but an instance that fits nowhere here cannot be
// placed there either.

// CapNode is a ready, eligible node's free resources.
type CapNode struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Pool     string   `json:"pool"`
	CPU      int64    `json:"cpu"` // MHz
	MemoryMB int64    `json:"memory_mb"`
	DiskMB   int64    `json:"disk_mb"`
	GPUs     []CapGPU `json:"gpus,omitempty"`
}

// CapGPU is a group of identical devices with how many are free.
type CapGPU struct {
	Vendor string `json:"vendor"`
	Type   string `json:"type"`
	Model  string `json:"model"`
	Free   int    `json:"free"`
}

// CapDemand is one task group: Count instances of the same size.
type CapDemand struct {
	Group string
	// Label names it in messages ("service web", "database server db-1").
	Label string
	// Pools in order of preference (a preferred pool, then the default one).
	Pools []string
	Count int
	// Global: one instance on every node of the first pool (Count unused).
	Global   bool
	CPU      int
	MemoryMB int
	DiskMB   int
	GPU      *GPU
	// Nodes: only these node IDs (a group whose volumes live there); empty:
	// any node of the pools.
	Nodes []string
	// Peak: new instances a deploy starts while the old ones still run
	// (Nomad's canaries: one for a rolling update or a canary, Count for
	// blue-green); 0: each old instance stops before its new one starts
	// (volumes, global services).
	Peak int
}

// GroupFit is how one task group fits.
type GroupFit struct {
	Group    string `json:"service"`
	Pool     string `json:"pool"`
	Count    int    `json:"count"`
	Placed   int    `json:"placed"`
	CPU      int    `json:"cpu"` // per instance
	MemoryMB int    `json:"memory_mb"`
	DiskMB   int    `json:"disk_mb"`
	GPUs     int    `json:"gpus,omitempty"`
	// Short: what the instances that did not fit need beyond what is left
	// free in the pool (all 0 while the room is split over nodes).
	ShortCPU      int64 `json:"short_cpu,omitempty"`
	ShortMemoryMB int64 `json:"short_memory_mb,omitempty"`
	ShortDiskMB   int64 `json:"short_disk_mb,omitempty"`
	// Largest: the node of the pool with the most free memory (before
	// this change's instances), nil without a node.
	Largest *CapNode `json:"largest_free_node,omitempty"`
	// Grows: an autoscaling group of the pool that adds nodes for it.
	Grows   string `json:"grows,omitempty"`
	Message string `json:"message,omitempty"`
}

// Fits reports whether every instance found room.
func (g GroupFit) Fits() bool { return g.Placed >= g.Count }

// FitResult is a whole change's fit.
type FitResult struct {
	Fits   bool       `json:"fits"`
	Groups []GroupFit `json:"groups"`
}

// Problems are the messages of the groups that do not fit (a pool that
// grows included: Grows says so).
func (f FitResult) Problems() []string {
	var out []string
	for _, g := range f.Groups {
		if !g.Fits() {
			out = append(out, g.Message)
		}
	}
	return out
}

// fitsOn: whether one instance of d has room on n (and the GPU group it
// takes, -1 without a GPU request).
func fitsOn(n *CapNode, d CapDemand) (bool, int) {
	if n.CPU < int64(d.CPU) || n.MemoryMB < int64(d.MemoryMB) || n.DiskMB < int64(d.DiskMB) {
		return false, -1
	}
	if d.GPU == nil || d.GPU.Count == 0 {
		return true, -1
	}
	for i, g := range n.GPUs {
		if d.GPU.Matches(g.Vendor, g.Type, g.Model) && g.Free >= d.GPU.Count {
			return true, i
		}
	}
	return false, -1
}

func take(n *CapNode, d CapDemand, gpu int) {
	n.CPU -= int64(d.CPU)
	n.MemoryMB -= int64(d.MemoryMB)
	n.DiskMB -= int64(d.DiskMB)
	if gpu >= 0 {
		n.GPUs[gpu].Free -= d.GPU.Count
	}
}

// Fit places the demands on the nodes (copied; the caller's are kept),
// the largest instances first.
func Fit(nodes []CapNode, demands []CapDemand) FitResult {
	free := make([]CapNode, len(nodes))
	for i, n := range nodes {
		free[i] = n
		free[i].GPUs = slices.Clone(n.GPUs)
	}
	order := make([]int, len(demands))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(demands[b].MemoryMB, demands[a].MemoryMB), cmp.Compare(demands[b].CPU, demands[a].CPU))
	})
	res := FitResult{Fits: true, Groups: make([]GroupFit, len(demands))}
	for _, i := range order {
		d := demands[i]
		pools := d.Pools
		if len(pools) == 0 {
			pools = []string{DefaultPool}
		}
		g := GroupFit{Group: d.Group, Pool: pools[0], Count: d.Count, CPU: d.CPU, MemoryMB: d.MemoryMB, DiskMB: d.DiskMB}
		if d.GPU != nil {
			g.GPUs = d.GPU.Count
		}
		allowed := func(n *CapNode) bool { return len(d.Nodes) == 0 || slices.Contains(d.Nodes, n.ID) }
		if d.Global {
			g.Count = 0
			for j := range free {
				n := &free[j]
				if n.Pool != pools[0] || !allowed(n) {
					continue
				}
				g.Count++
				if ok, gpu := fitsOn(n, d); ok {
					take(n, d, gpu)
					g.Placed++
				}
			}
			if g.Count == 0 {
				g.Count = 1 // no node at all: nowhere to run (the message says so)
			}
		} else {
			for range d.Count {
				placed := false
				for _, p := range pools {
					best, bestGPU := -1, -1
					for j := range free {
						n := &free[j]
						if n.Pool != p || !allowed(n) {
							continue
						}
						if ok, gpu := fitsOn(n, d); ok && (best < 0 || n.MemoryMB > free[best].MemoryMB) {
							best, bestGPU = j, gpu
						}
					}
					if best >= 0 {
						take(&free[best], d, bestGPU)
						placed = true
						break
					}
				}
				if placed {
					g.Placed++
				}
			}
		}
		if !g.Fits() {
			res.Fits = false
			missing := int64(g.Count - g.Placed)
			var leftCPU, leftMem, leftDisk int64
			for _, n := range free {
				if n.Pool == g.Pool && allowed(&n) {
					leftCPU += max(n.CPU, 0)
					leftMem += max(n.MemoryMB, 0)
					leftDisk += max(n.DiskMB, 0)
				}
			}
			g.ShortCPU = max(0, missing*int64(d.CPU)-leftCPU)
			g.ShortMemoryMB = max(0, missing*int64(d.MemoryMB)-leftMem)
			g.ShortDiskMB = max(0, missing*int64(d.DiskMB)-leftDisk)
			for j := range nodes { // before this change: what the message compares with
				n := &nodes[j]
				if n.Pool == g.Pool && allowed(n) {
					if l := g.Largest; l == nil || n.MemoryMB > l.MemoryMB || n.MemoryMB == l.MemoryMB && n.CPU > l.CPU {
						c := *n
						c.GPUs = nil
						g.Largest = &c
					}
				}
			}
			g.Message = fitMessage(g, d)
		}
		res.Groups[i] = g
	}
	return res
}

// FmtMB shows megabytes as MiB or GiB ("512 MiB", "2 GiB", "1.5 GiB").
func FmtMB(mb int64) string {
	if mb >= 1024 {
		s := strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.1f", float64(mb)/1024), "0"), ".")
		return s + " GiB"
	}
	return fmt.Sprintf("%d MiB", mb)
}

// fitMessage: "service web: 2 of 3 instances do not fit in pool default
// (each 500 MHz CPU, 1 GiB memory): needs 2 GiB more memory; the largest
// free node (n1) has 1800 MHz CPU, 512 MiB memory, 20 GiB disk free".
func fitMessage(g GroupFit, d CapDemand) string {
	what := cmp.Or(d.Label, "service "+g.Group)
	each := fmt.Sprintf("%d MHz CPU, %s memory, %s disk", d.CPU, FmtMB(int64(d.MemoryMB)), FmtMB(int64(d.DiskMB)))
	if g.GPUs > 0 {
		each += fmt.Sprintf(", %d GPU", g.GPUs)
	}
	where := "in pool " + g.Pool
	if len(d.Nodes) > 0 {
		where += " on the node with its volumes"
	}
	m := fmt.Sprintf("%s: %d of %d instances do not fit %s (each %s)", what, g.Count-g.Placed, g.Count, where, each)
	if g.Count == 0 || g.Largest == nil {
		m = fmt.Sprintf("%s: no ready, eligible node %s", what, where)
	} else {
		var short []string
		if g.ShortMemoryMB > 0 {
			short = append(short, FmtMB(g.ShortMemoryMB)+" more memory")
		}
		if g.ShortCPU > 0 {
			short = append(short, fmt.Sprintf("%d MHz more CPU", g.ShortCPU))
		}
		if g.ShortDiskMB > 0 {
			short = append(short, FmtMB(g.ShortDiskMB)+" more disk")
		}
		if len(short) > 0 {
			m += ": needs " + strings.Join(short, ", ")
		} else {
			m += ": the free room is split over nodes, none has enough for one"
		}
		l := g.Largest
		m += fmt.Sprintf("; the largest free node (%s) has %d MHz CPU, %s memory, %s disk free", l.Name, max(l.CPU, 0), FmtMB(max(l.MemoryMB, 0)), FmtMB(max(l.DiskMB, 0)))
	}
	if g.Grows != "" {
		m += "; autoscaling group " + g.Grows + " adds nodes"
	}
	return m
}

// SetGrows marks the groups that do not fit in a pool an autoscaling
// group will grow for them (grows: the group's name, "" none), and
// rewrites their message. A group bound to its volumes' node cannot move
// to a new one.
func (f *FitResult) SetGrows(grows func(pool string, d CapDemand) string, demands []CapDemand) {
	for i := range f.Groups {
		g := &f.Groups[i]
		if g.Fits() || i >= len(demands) || len(demands[i].Nodes) > 0 {
			continue
		}
		if name := grows(g.Pool, demands[i]); name != "" {
			g.Grows = name
			g.Message = fitMessage(*g, demands[i])
		}
	}
}

// Grew lists the groups of after that ask for more than in before: new,
// more instances, bigger ones or another pool (a capacity rule refuses
// only those: a save that adds nothing is never in the way).
func Grew(before, after []CapDemand) map[string]bool {
	was := map[string]CapDemand{}
	for _, d := range before {
		was[d.Group] = d
	}
	out := map[string]bool{}
	for _, d := range after {
		o, ok := was[d.Group]
		gpus := func(c CapDemand) int {
			if c.GPU == nil {
				return 0
			}
			return c.GPU.Count
		}
		if !ok || d.Count > o.Count || d.Global && !o.Global || d.CPU > o.CPU || d.MemoryMB > o.MemoryMB || d.DiskMB > o.DiskMB ||
			gpus(d) > gpus(o) || !slices.Equal(d.Pools, o.Pools) {
			out[d.Group] = true
		}
	}
	return out
}

// Warnings: the messages of groups that do not fit and that no
// autoscaling group will make room for.
func (f FitResult) Warnings() []string {
	var out []string
	for _, g := range f.Groups {
		if !g.Fits() && g.Grows == "" {
			out = append(out, g.Message)
		}
	}
	return out
}

// AppDemands are the task groups an app's services ask for (sidecars
// included as Nomad sizes the group), with the counts render gives them:
// a paused app, a sleeping service, one waiting for a volume restore and
// one whose schedule entry is off ask for none; a schedule entry sets
// the count (or bounds it); an autoscaled service asks for its count
// (the deploy keeps the live one), at least its minimum.
func AppDemands(a *App) []CapDemand {
	if a.IsPaused() {
		return nil
	}
	var out []CapDemand
	for _, sv := range a.Services {
		if a.Asleep(sv.Name) || a.RestoringService(sv.Name) {
			continue
		}
		d := CapDemand{Group: sv.Name, Label: "service " + sv.Name, Pools: sv.Placement.pools(), Count: sv.Count, Global: sv.Global(),
			CPU: sv.GroupCPU(), MemoryMB: sv.GroupMemoryMB(), DiskMB: cmp.Or(sv.DiskMB, DefaultDiskMB), GPU: sv.GPU}
		if sv.Autoscale != nil && sv.Autoscale.Min > d.Count {
			d.Count = sv.Autoscale.Min
		}
		if sc, ok := a.Scheduled[sv.Name]; ok {
			switch {
			case sc.Off():
				continue
			case sv.Autoscale != nil:
				d.Count = max(sc.Min, min(d.Count, sc.Max))
			default:
				d.Count = sc.Count
			}
		}
		if d.Count <= 0 && !d.Global {
			continue
		}
		// What render's update block starts beside the old instances.
		if !d.Global && len(sv.Volumes) == 0 {
			d.Peak = 1
			if sv.Staged() && sv.Deploy.Strategy == StrategyBlueGreen {
				d.Peak = d.Count
			}
		}
		out = append(out, d)
	}
	return out
}

// DBDemands are a database's task groups: a server per member and its
// pooler.
func DBDemands(d *Database) []CapDemand {
	pools := d.Placement.pools()
	n := 1
	if d.HA() {
		n = d.Members()
	}
	// The setup task beside the server (render/db.go: pgSetupTask, s3SetupTask).
	cpu, mem := d.CPU, d.MemoryMB
	switch {
	case d.Kind == "postgres" && (len(d.Extensions) > 0 || d.PITR() || d.Origin != nil || d.HA()):
		cpu, mem = cpu+100, mem+64
	case d.Kind == "s3":
		cpu, mem = cpu+50, mem+32
	}
	var out []CapDemand
	for i := range n {
		out = append(out, CapDemand{Group: MemberGroup(i), Label: "database server " + MemberGroup(i), Pools: pools, Count: 1, CPU: cpu, MemoryMB: mem, DiskMB: DefaultDiskMB})
	}
	if d.Pooler != nil && d.Kind == "postgres" {
		out = append(out, CapDemand{Group: "pool", Label: "connection pooler", Pools: pools, Count: 1, CPU: PoolerCPU, MemoryMB: PoolerMemoryMB, DiskMB: DefaultDiskMB})
	}
	return out
}

// FullInDays forecasts when a reservation (percent points [unix seconds,
// value]) reaches 100% at the growth of a least-squares line through
// them: whole days from now, at most a year. ok is false without growth
// or with less than two days of points.
func FullInDays(points [][2]float64, now time.Time) (int, bool) {
	if len(points) < 3 || points[len(points)-1][0]-points[0][0] < 2*86400 {
		return 0, false
	}
	var sx, sy, sxx, sxy float64
	n := float64(len(points))
	t0 := points[0][0]
	for _, p := range points {
		x, y := (p[0]-t0)/86400, p[1]
		sx, sy, sxx, sxy = sx+x, sy+y, sxx+x*x, sxy+x*y
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return 0, false
	}
	slope := (n*sxy - sx*sy) / den // percent points a day
	if slope <= 0.01 {
		return 0, false
	}
	cur := points[len(points)-1][1]
	if cur >= 100 {
		return 0, true
	}
	days := (100 - cur) / slope
	days -= now.Sub(time.Unix(int64(points[len(points)-1][0]), 0)).Hours() / 24
	if days > 365 {
		return 0, false
	}
	return max(0, int(math.Ceil(days))), true
}
