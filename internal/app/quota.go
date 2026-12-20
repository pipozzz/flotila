package app

import (
	"errors"
	"fmt"
	"strings"
)

// Quota limits what a project's apps and databases may reserve (0: no
// limit). CPU and memory are what Nomad reserves for them: every
// instance of every service (an autoscaled service at its max) plus
// every database. Volumes are counted, not sized: flotila's host volumes
// have no fixed size.
type Quota struct {
	CPU       int `json:"cpu,omitempty"` // MHz
	MemoryMB  int `json:"memory_mb,omitempty"`
	Apps      int `json:"apps,omitempty"`
	Databases int `json:"databases,omitempty"`
	Volumes   int `json:"volumes,omitempty"`
}

// Usage is what apps and databases reserve, in the quota's units.
type Usage struct {
	CPU       int `json:"cpu"`
	MemoryMB  int `json:"memory_mb"`
	Apps      int `json:"apps"`
	Databases int `json:"databases"`
	Volumes   int `json:"volumes"`
	// VolumeBytes: what the measured volumes hold (VolumesSized of
	// Volumes; server/volumeusage.go). Not limited by quotas.
	VolumeBytes  int64 `json:"volume_bytes,omitempty"`
	VolumesSized int   `json:"volumes_sized,omitempty"`
}

// Empty: no limit at all.
func (q Quota) Empty() bool { return q == Quota{} }

func (q Quota) Validate() error {
	if q.CPU < 0 || q.MemoryMB < 0 || q.Apps < 0 || q.Databases < 0 || q.Volumes < 0 {
		return errors.New("quota: limits are 0 (none) or more")
	}
	return nil
}

func (u Usage) Add(o Usage) Usage {
	return Usage{CPU: u.CPU + o.CPU, MemoryMB: u.MemoryMB + o.MemoryMB, Apps: u.Apps + o.Apps, Databases: u.Databases + o.Databases,
		Volumes: u.Volumes + o.Volumes, VolumeBytes: u.VolumeBytes + o.VolumeBytes, VolumesSized: u.VolumesSized + o.VolumesSized}
}

// AppUsage is what an app reserves (after Defaults). Cron jobs, release
// commands and one-off runs are short and not counted.
func AppUsage(a *App) Usage {
	u := Usage{Apps: 1}
	for _, s := range a.Services {
		n := s.Count
		if s.Autoscale != nil && s.Autoscale.Max > n {
			n = s.Autoscale.Max
		}
		for _, en := range s.Schedule { // the largest count a schedule entry sets
			if en.Count != nil && *en.Count > n {
				n = *en.Count
			}
			n = max(n, en.Max)
		}
		u.CPU += n * s.CPU
		u.MemoryMB += n * s.MemoryMB
		u.Volumes += len(s.Volumes)
	}
	return u
}

// PoolerCPU and PoolerMemoryMB are what a database's PgBouncer reserves.
const (
	PoolerCPU      = 100
	PoolerMemoryMB = 64
)

// DBUsage is what a database reserves (after Defaults): each server (the
// primary and its replicas) with its volume, and its pooler.
func DBUsage(d *Database) Usage {
	n := 1
	if d.HA() {
		n = d.Members()
	}
	u := Usage{CPU: n * d.CPU, MemoryMB: n * d.MemoryMB, Databases: 1, Volumes: n}
	if d.Pooler != nil {
		u.CPU += PoolerCPU
		u.MemoryMB += PoolerMemoryMB
	}
	return u
}

// Check refuses a change of one app or database (before → after) that
// grows something past the limit with total, the project's usage after
// the change. A change that does not grow a resource passes even when the
// project is over (a limit lowered below what runs).
func (q Quota) Check(total, before, after Usage) error {
	var over []string
	check := func(name, unit string, limit, total, before, after int) {
		if limit > 0 && total > limit && after > before {
			over = append(over, fmt.Sprintf("%s %d%s of %d%s", name, total, unit, limit, unit))
		}
	}
	check("cpu", " MHz", q.CPU, total.CPU, before.CPU, after.CPU)
	check("memory", " MB", q.MemoryMB, total.MemoryMB, before.MemoryMB, after.MemoryMB)
	check("apps", "", q.Apps, total.Apps, before.Apps, after.Apps)
	check("databases", "", q.Databases, total.Databases, before.Databases, after.Databases)
	check("volumes", "", q.Volumes, total.Volumes, before.Volumes, after.Volumes)
	if len(over) > 0 {
		return fmt.Errorf("over the project's quota: %s", strings.Join(over, ", "))
	}
	return nil
}
