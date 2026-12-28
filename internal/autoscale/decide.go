// Package autoscale decides how many nodes an autoscaling group (one Nomad
// node pool) should have and talks to the cloud that makes them.
package autoscale

import "fmt"

// Limits are a group's settings that the decision uses.
type Limits struct {
	Min, Max, Desired   int
	UpCPU, UpMemory     int // percent reserved at or above which to add a node
	DownCPU, DownMemory int // percent reserved at or below which (both) to remove one
	CooldownOK          bool
	Enabled             bool
}

// Observed is what the pool looks like now.
type Observed struct {
	Ready       int     // ready, eligible nodes in the pool (manual + autoscaled)
	Joining     int     // servers created that have not joined yet
	Removable   int     // ready nodes this group created that hold no data (it removes only those)
	CPU, Memory float64 // percent of the ready nodes' capacity reserved by allocations
	Blocked     int     // evaluations waiting for room in this pool
}

type Action string

const (
	None Action = "none"
	Up   Action = "up"
	Down Action = "down"
)

// Decide returns the new desired count, what to do now, and why.
//
// The group first converges on Desired: fewer nodes than desired adds one,
// more removes one of its own. Only when the pool is at Desired does load
// move Desired by one: reserved CPU or memory at the up threshold, or any
// blocked evaluation, raises it; both under the down thresholds (and still
// under the up ones with a node less) lowers it. One change per cooldown,
// except reaching Min.
func Decide(l Limits, o Observed) (desired int, act Action, why string) {
	desired = clamp(l.Desired, l.Min, l.Max)
	if !l.Enabled {
		return desired, None, "disabled"
	}
	have := o.Ready + o.Joining
	if o.Joining > 0 {
		return desired, None, fmt.Sprintf("waiting for %d node(s) to join", o.Joining)
	}
	if have < l.Min {
		return desired, Up, fmt.Sprintf("%d node(s), min %d", have, l.Min)
	}
	if !l.CooldownOK {
		return desired, None, "cooldown"
	}
	if have == desired {
		switch {
		case o.Blocked > 0 && desired < l.Max:
			desired++
		case (o.CPU >= float64(l.UpCPU) || o.Memory >= float64(l.UpMemory)) && desired < l.Max:
			desired++
		case o.Blocked == 0 && o.CPU <= float64(l.DownCPU) && o.Memory <= float64(l.DownMemory) &&
			desired > l.Min && o.Ready > 1 && o.Removable > 0 && fitsWithOneLess(l, o):
			desired--
		}
	}
	switch {
	case have < desired:
		return desired, Up, fmt.Sprintf("%d node(s), desired %d (CPU %.0f%%, memory %.0f%%, %d blocked)", have, desired, o.CPU, o.Memory, o.Blocked)
	case o.Ready > desired && o.Removable > 0:
		return desired, Down, fmt.Sprintf("%d node(s), desired %d (CPU %.0f%%, memory %.0f%%)", o.Ready, desired, o.CPU, o.Memory)
	case o.Ready > desired:
		return desired, None, fmt.Sprintf("%d node(s), desired %d, but the extra ones hold data or were not made by this group", o.Ready, desired)
	}
	return desired, None, fmt.Sprintf("at desired %d (CPU %.0f%%, memory %.0f%%)", desired, o.CPU, o.Memory)
}

// fitsWithOneLess: the load of the pool on one node less stays under the up
// thresholds (else removing it would add it back at once).
func fitsWithOneLess(l Limits, o Observed) bool {
	f := float64(o.Ready) / float64(o.Ready-1)
	return o.CPU*f < float64(l.UpCPU) && o.Memory*f < float64(l.UpMemory)
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}
