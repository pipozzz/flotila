package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Self-adjusting sizes (server/autosize.go): a service with AutoSize gets
// its memory and CPU set by flotila between the given bounds. Running out
// of memory raises it at once; once a day the metrics of up to a week
// raise or lower it (Rightsize). A smaller size that fails (an
// out-of-memory kill within a week, or a deploy that does not turn
// healthy) is undone and not tried again for two weeks.

// AutoSize are a service's bounds. A pair left out (0) leaves that
// resource alone.
type AutoSize struct {
	MinMemoryMB int `json:"min_memory_mb,omitempty"`
	MaxMemoryMB int `json:"max_memory_mb,omitempty"`
	MinCPU      int `json:"min_cpu,omitempty"`
	MaxCPU      int `json:"max_cpu,omitempty"`
}

const (
	autoSizeEvery     = 24 * time.Hour      // between changes that are not urgent
	autoSizeWatch     = 7 * 24 * time.Hour  // a smaller size is undone within
	autoSizeHold      = 14 * 24 * time.Hour // no smaller size after an undo
	autoSizeRetry     = time.Hour           // after a size that failed to deploy
	autoSizeLowerData = 72                  // hours of metrics before a smaller size
)

func (sv *Service) validateAutoSize(pre string) []error {
	z := sv.AutoSize
	if z == nil {
		return nil
	}
	pre += "auto_size: "
	var errs []error
	pair := func(what string, lo, hi, least, most, cur int, unit string) {
		switch {
		case lo == 0 && hi == 0:
		case lo < least || hi < lo || hi > most:
			errs = append(errs, fmt.Errorf(pre+"%d <= min_%s <= max_%s <= %d", least, what, what, most))
		case cur < lo || cur > hi:
			errs = append(errs, fmt.Errorf(pre+"%s is %d, outside its bounds %d-%d%s", what, cur, lo, hi, unit))
		}
	}
	pair("memory_mb", z.MinMemoryMB, z.MaxMemoryMB, 16, MemoryMaxLimitMB, sv.MemoryMB, " MB")
	pair("cpu", z.MinCPU, z.MaxCPU, 10, 256000, sv.CPU, " MHz")
	if z.MaxMemoryMB == 0 && z.MaxCPU == 0 {
		errs = append(errs, errors.New(pre+"set min_memory_mb and max_memory_mb, min_cpu and max_cpu, or both"))
	}
	if sv.MemoryMaxMB > 0 && z.MaxMemoryMB > 0 {
		errs = append(errs, errors.New(pre+"not with memory_max_mb: the bounds already let the memory grow"))
	}
	if as := sv.Autoscale; as != nil && (as.CPU > 0 || as.Memory > 0) {
		errs = append(errs, errors.New(pre+"not with autoscaling on CPU or memory: both would answer the same load"))
	}
	return errs
}

// Holds: the size is within the bounds.
func (z *AutoSize) Holds(cpu, memMB int) bool {
	return z != nil && (z.MaxCPU == 0 || cpu >= z.MinCPU && cpu <= z.MaxCPU) &&
		(z.MaxMemoryMB == 0 || memMB >= z.MinMemoryMB && memMB <= z.MaxMemoryMB)
}

// KeepAutoSize keeps the sizes flotila chose (old's) for services of a
// new version that still adjust themselves and whose bounds hold them: a
// file in a repository names only the size to start with.
func (a *App) KeepAutoSize(old *App) {
	if old == nil {
		return
	}
	for i := range a.Services {
		sv := &a.Services[i]
		o := old.Service(sv.Name)
		if sv.AutoSize == nil || o == nil || o.AutoSize == nil {
			continue
		}
		sv.CPU, sv.MemoryMB = sv.AutoSize.Keep(sv.CPU, sv.MemoryMB, o.CPU, o.MemoryMB)
	}
}

// Keep is the size a new version of the service gets: the current one of
// each adjusted resource when the bounds hold it, else the given one.
func (z *AutoSize) Keep(cpu, memMB, curCPU, curMemMB int) (int, int) {
	if z.MaxCPU > 0 && curCPU >= z.MinCPU && curCPU <= z.MaxCPU {
		cpu = curCPU
	}
	if z.MaxMemoryMB > 0 && curMemMB >= z.MinMemoryMB && curMemMB <= z.MaxMemoryMB {
		memMB = curMemMB
	}
	return cpu, memMB
}

// Size changes.
const (
	SizeRaised  = "raised"
	SizeLowered = "lowered"
	SizeUndone  = "undone"
)

// SizeChange is the last change flotila made to a service's size.
type SizeChange struct {
	At           time.Time `json:"at"`
	Kind         string    `json:"kind"` // raised | lowered | undone
	FromCPU      int       `json:"from_cpu"`
	FromMemoryMB int       `json:"from_memory_mb"`
	CPU          int       `json:"cpu"`
	MemoryMB     int       `json:"memory_mb"`
	Reason       string    `json:"reason"`
	// Hold: no smaller size before (after an undo).
	Hold time.Time `json:"hold,omitzero"`
}

// AutoSizeFacts are what NextSize decides on.
type AutoSizeFacts struct {
	Now  time.Time
	Last *SizeChange // nil: none yet
	// OOMs: out-of-memory kills of the running version since Last, in the
	// last hour. Failed: the deploy of Last did not turn healthy.
	OOMs   int
	Failed bool
	// Usage since Last (at most a week); nil: no metrics.
	Usage *SizeUsage
}

// AutoSizeDue: a change that is not urgent may be made now.
func AutoSizeDue(last *SizeChange, now time.Time) bool {
	return last == nil || now.Sub(last.At) >= autoSizeEvery
}

// NextSize decides the service's next size; nil: it stays.
func (sv *Service) NextSize(f AutoSizeFacts) *SizeChange {
	z := sv.AutoSize
	if z == nil {
		return nil
	}
	c := SizeChange{At: f.Now, FromCPU: sv.CPU, FromMemoryMB: sv.MemoryMB, CPU: sv.CPU, MemoryMB: sv.MemoryMB}
	done := func() *SizeChange {
		if z.MaxCPU > 0 {
			c.CPU = min(max(c.CPU, z.MinCPU), z.MaxCPU)
		} else {
			c.CPU = sv.CPU
		}
		if z.MaxMemoryMB > 0 {
			c.MemoryMB = min(max(c.MemoryMB, z.MinMemoryMB), z.MaxMemoryMB)
		} else {
			c.MemoryMB = sv.MemoryMB
		}
		if c.CPU == sv.CPU && c.MemoryMB == sv.MemoryMB {
			return nil
		}
		return &c
	}
	last := f.Last
	// Somebody set another size since: the last change no longer counts,
	// only its hold.
	ours := last != nil && last.CPU == sv.CPU && last.MemoryMB == sv.MemoryMB
	if last != nil {
		c.Hold = last.Hold
	}
	switch {
	case ours && f.Failed && last.Kind != SizeUndone:
		c.Kind, c.CPU, c.MemoryMB = SizeUndone, last.FromCPU, last.FromMemoryMB
		c.Reason = "the deploy with the new size did not turn healthy"
		if last.Kind == SizeLowered {
			c.Hold = f.Now.Add(autoSizeHold)
		}
		return done()
	case f.OOMs > 0 && ours && last.Kind == SizeLowered && f.Now.Sub(last.At) < autoSizeWatch && last.FromMemoryMB > sv.MemoryMB:
		c.Kind, c.CPU, c.MemoryMB = SizeUndone, max(last.FromCPU, sv.CPU), last.FromMemoryMB
		c.Reason = "ran out of memory with the smaller size"
		c.Hold = f.Now.Add(autoSizeHold)
		return done()
	case f.OOMs > 0:
		if last != nil && last.Kind == SizeUndone && f.Now.Sub(last.At) < autoSizeRetry {
			return nil // the bigger size just failed to deploy
		}
		c.Kind, c.MemoryMB, c.Reason = SizeRaised, roundUp(float64(sv.MemoryMB)*1.5, 16), "ran out of memory"
		return done()
	}
	// The rest is not urgent, and a restart of a service with volumes is
	// an outage.
	if f.Usage == nil || len(sv.Volumes) > 0 || !AutoSizeDue(last, f.Now) {
		return nil
	}
	u := *f.Usage
	u.OOMKills = 0 // handled above
	cpu, mem := Rightsize(sv.CPU, sv.MemoryMB, u)
	lower := u.Hours >= autoSizeLowerData && !f.Now.Before(c.Hold)
	var why []string
	take := func(on bool, name string, r Resource, to *int) {
		switch {
		case !on:
		case r.Verdict == SizeUnder:
			*to = r.Suggested
			why = append(why, name+" "+r.Reason)
		case r.Verdict == SizeOver && lower:
			*to = max(r.Suggested, r.Reserved/2) // step by step
			why = append(why, name+" "+r.Reason)
		}
	}
	take(z.MaxCPU > 0, "CPU", cpu, &c.CPU)
	take(z.MaxMemoryMB > 0, "memory", mem, &c.MemoryMB)
	c.Reason = strings.Join(why, "; ")
	n := done()
	if n != nil {
		n.Kind = SizeRaised
		if n.CPU < sv.CPU || n.MemoryMB < sv.MemoryMB {
			n.Kind = SizeLowered
		}
	}
	return n
}
