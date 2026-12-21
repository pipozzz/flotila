package app

import "fmt"

// Memory oversubscription: a service reserves MemoryMB (what the scheduler
// places it by, what quotas and costs count) and may use up to MemoryMaxMB
// when its node has memory to spare. Nomad honours memory_max only while
// its scheduler configuration has memory oversubscription on; the control
// plane refuses the field otherwise (server/memorymax.go).

// MemoryMaxLimitMB is the highest memory_max_mb (64 GiB).
const MemoryMaxLimitMB = 64 << 10

// MemoryOversubscriptionHint is the command that turns it on.
const MemoryOversubscriptionHint = "nomad operator scheduler set-config -memory-oversubscription=true"

func (sv *Service) validateMemoryMax() error {
	switch {
	case sv.MemoryMaxMB == 0:
		return nil
	case sv.MemoryMaxMB < 0 || sv.MemoryMaxMB > MemoryMaxLimitMB:
		return fmt.Errorf("memory_max_mb: 0 (none) or up to %d", MemoryMaxLimitMB)
	case sv.MemoryMaxMB < sv.MemoryMB:
		return fmt.Errorf("memory_max_mb (%d) must be at least memory_mb (%d)", sv.MemoryMaxMB, sv.MemoryMB)
	}
	return nil
}

// MemoryLimit is what an instance may use before it is killed: memory_max_mb,
// or the reservation without it.
func (sv *Service) MemoryLimit() int {
	return max(sv.MemoryMaxMB, sv.MemoryMB)
}

// Bursts: the service may use more memory than it reserves.
func (sv *Service) Bursts() bool {
	return sv.MemoryMaxMB > sv.MemoryMB
}
