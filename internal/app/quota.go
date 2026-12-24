package app

import (
	"errors"
	"fmt"
	"strings"
)

// Quota limits what a project's apps and databases may reserve (0: no
// limit). CPU and memory are what Nomad reserves for them: every
// instance of every service (an autoscaled service at its max) plus
// every database. Volumes are counted by Volumes; flotila's host volumes
// have no fixed size, so VolumeGB caps what they hold as measured (every
// hour, server/volumeusage.go): a project at or over it gets no new
// volumes, while the ones it has keep growing (no filesystem limit).
type Quota struct {
	CPU       int `json:"cpu,omitempty"` // MHz
	MemoryMB  int `json:"memory_mb,omitempty"`
	Apps      int `json:"apps,omitempty"`
	Databases int `json:"databases,omitempty"`
	Volumes   int `json:"volumes,omitempty"`
	// VolumeGB: the sum of the measured sizes of the project's volumes
	// (apps' and databases'); a volume not measured yet counts 0.
	VolumeGB int `json:"volume_gb,omitempty"`
	// GPUs: devices the services ask for (gpu.go), each instance's.
	GPUs int `json:"gpus,omitempty"`
}

// Usage is what apps and databases reserve, in the quota's units.
type Usage struct {
	CPU       int `json:"cpu"`
	MemoryMB  int `json:"memory_mb"`
	Apps      int `json:"apps"`
	Databases int `json:"databases"`
	Volumes   int `json:"volumes"`
	// VolumeBytes: what the measured volumes hold (VolumesSized of
	// Volumes; server/volumeusage.go), limited by Quota.VolumeGB.
	VolumeBytes  int64 `json:"volume_bytes,omitempty"`
	VolumesSized int   `json:"volumes_sized,omitempty"`
	GPUs         int   `json:"gpus,omitempty"`
}

// Empty: no limit at all.
func (q Quota) Empty() bool { return q == Quota{} }

func (q Quota) Validate() error {
	if q.CPU < 0 || q.MemoryMB < 0 || q.Apps < 0 || q.Databases < 0 || q.Volumes < 0 || q.VolumeGB < 0 || q.GPUs < 0 {
		return errors.New("quota: limits are 0 (none) or more")
	}
	return nil
}

func (u Usage) Add(o Usage) Usage {
	return Usage{CPU: u.CPU + o.CPU, MemoryMB: u.MemoryMB + o.MemoryMB, Apps: u.Apps + o.Apps, Databases: u.Databases + o.Databases,
		Volumes: u.Volumes + o.Volumes, VolumeBytes: u.VolumeBytes + o.VolumeBytes, VolumesSized: u.VolumesSized + o.VolumesSized, GPUs: u.GPUs + o.GPUs}
}

// AppUsage is what an app reserves (after Defaults). Cron jobs, release
// commands and one-off runs are short and not counted; memory_max_mb is
// not reserved (memory.go), so memory counts memory_mb. A paused app
// (pause.go) counts its volumes only.
func AppUsage(a *App) Usage {
	u := Usage{Apps: 1}
	for _, s := range a.Services {
		if a.IsPaused() { // a paused app reserves only its volumes
			u.Volumes += len(s.OwnVolumes())
			continue
		}
		n := s.Count
		if s.Global() { // one instance per eligible node
			n = max(a.GlobalNodes[s.Name], 1)
		}
		if s.Autoscale != nil && s.Autoscale.Max > n {
			n = s.Autoscale.Max
		}
		for _, en := range s.Schedule { // the largest count a schedule entry sets
			if en.Count != nil && *en.Count > n {
				n = *en.Count
			}
			n = max(n, en.Max)
		}
		u.CPU += n * s.GroupCPU() // with its sidecars (sidecars.go)
		u.MemoryMB += n * s.GroupMemoryMB()
		u.GPUs += n * s.GPUs()
		u.Volumes += len(s.OwnVolumes())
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
// project is over (a limit lowered below what runs). Volume size is
// measured, not reserved: total.VolumeBytes is the last measurement, and a
// change adding volumes is refused while it is at or over VolumeGB.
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
	check("gpus", "", q.GPUs, total.GPUs, before.GPUs, after.GPUs)
	if q.VolumeGB > 0 && after.Volumes > before.Volumes && total.VolumeBytes >= q.VolumeBytes() {
		over = append(over, fmt.Sprintf("volume size %s of %d GB measured (new volumes are refused until it is under)",
			FmtGB(total.VolumeBytes), q.VolumeGB))
	}
	if len(over) > 0 {
		return fmt.Errorf("over the project's quota: %s", strings.Join(over, ", "))
	}
	return nil
}

// VolumeBytes is VolumeGB in bytes (GB: 1024³ like the prices).
func (q Quota) VolumeBytes() int64 { return int64(q.VolumeGB) * GiB }

// FmtGB shows bytes as GB with up to two decimals ("12.34 GB", "0 GB").
func FmtGB(b int64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", float64(b)/GiB), "0"), ".") + " GB"
}
