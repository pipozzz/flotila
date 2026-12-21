package app

import (
	"fmt"
	"math"
	"strings"
)

// Right-sizing: a service's reserved CPU and memory against what its
// instances used over a window (the metrics history). Suggestions keep
// headroom over the busy level (CPU: the 95th percentile; memory: the
// peak, since running out of memory kills the instance) and only speak up
// when the change is worth it.

// SizeUsage is what a service's busiest instance used over the window.
type SizeUsage struct {
	CPUP95    float64 // MHz
	CPUMax    float64 // MHz
	MemP95    float64 // MB
	MemPeak   float64 // MB
	OOMKills  int     // instances killed for memory in the window
	Throttled float64 // share of the window the CPU was throttled (0-1)
	Hours     float64 // hours of data in the window
}

// Verdicts.
const (
	SizeOK      = "ok"
	SizeOver    = "over"    // over-provisioned: reserve less
	SizeUnder   = "under"   // under-provisioned: reserve more
	SizeUnknown = "unknown" // not enough data
)

// RightsizeMinHours: less data than this gives no suggestion.
const RightsizeMinHours = 24

// Headroom over the busy level, and how far reserved must be from the
// suggestion before it is one (a smaller saving is not worth a redeploy).
const (
	cpuHeadroom = 1.3
	memHeadroom = 1.25
	overRatio   = 0.7 // suggest less only below 70% of the reservation
	minCPUStep  = 50  // MHz
	minMemStep  = 64  // MB
)

// Resource is one resource's reservation and suggestion.
type Resource struct {
	Reserved  int     `json:"reserved"`
	Busy      float64 `json:"busy"` // CPU: p95 MHz; memory: p95 MB
	Peak      float64 `json:"peak"` // the window's maximum
	Suggested int     `json:"suggested"`
	// Memory of a service with memory_max_mb: its limit and the suggested
	// one (RightsizeMemoryMax); Reserved and Suggested stay the reservation.
	ReservedMax  int    `json:"reserved_max,omitempty"`
	SuggestedMax int    `json:"suggested_max,omitempty"`
	Verdict      string `json:"verdict"`
	Reason       string `json:"reason,omitempty"`
}

func roundUp(v float64, to int) int {
	return int(math.Ceil(v/float64(to))) * to
}

// Rightsize compares a service's reservation (cpu MHz, memory MB) with
// its usage.
func Rightsize(cpu, memMB int, u SizeUsage) (c, m Resource) {
	c = Resource{Reserved: cpu, Busy: u.CPUP95, Peak: u.CPUMax, Suggested: cpu, Verdict: SizeOK}
	m = Resource{Reserved: memMB, Busy: u.MemP95, Peak: u.MemPeak, Suggested: memMB, Verdict: SizeOK}
	if u.Hours < RightsizeMinHours {
		c.Verdict, m.Verdict = SizeUnknown, SizeUnknown
		r := fmt.Sprintf("%.0f hours of metrics; at least %d are needed", u.Hours, RightsizeMinHours)
		c.Reason, m.Reason = r, r
		return
	}

	// CPU: Nomad's CPU is a share, not a cap, so the busy level can pass
	// the reservation (the instance takes what is free on its node).
	want := max(roundUp(u.CPUP95*cpuHeadroom, 10), 10)
	switch {
	case u.Throttled > 0.01 || u.CPUP95 > float64(cpu):
		c.Verdict, c.Suggested = SizeUnder, max(want, roundUp(float64(cpu)*1.25, 10))
		if u.Throttled > 0.01 {
			c.Reason = fmt.Sprintf("throttled %.0f%% of the time", u.Throttled*100)
		} else {
			c.Reason = fmt.Sprintf("busy at %.0f MHz, above the %d reserved: it lives on what other tasks leave free", u.CPUP95, cpu)
		}
	case float64(want) < float64(cpu)*overRatio && cpu-want >= minCPUStep:
		c.Verdict, c.Suggested = SizeOver, want
		c.Reason = fmt.Sprintf("busy at %.0f MHz (95th percentile) of %d reserved", u.CPUP95, cpu)
	}

	// Memory: from the peak; an OOM kill means the peak was cut short.
	wantMem := max(roundUp(u.MemPeak*memHeadroom, 16), 16)
	switch {
	case u.OOMKills > 0:
		m.Verdict, m.Suggested = SizeUnder, max(wantMem, roundUp(float64(memMB)*1.5, 16))
		m.Reason = fmt.Sprintf("%d out-of-memory kills", u.OOMKills)
	case u.MemPeak > float64(memMB)*0.9:
		m.Verdict, m.Suggested = SizeUnder, max(wantMem, roundUp(float64(memMB)*1.25, 16))
		m.Reason = fmt.Sprintf("peaked at %.0f MB of %d reserved", u.MemPeak, memMB)
	case float64(wantMem) < float64(memMB)*overRatio && memMB-wantMem >= minMemStep:
		m.Verdict, m.Suggested = SizeOver, wantMem
		m.Reason = fmt.Sprintf("peaked at %.0f MB of %d reserved", u.MemPeak, memMB)
	}
	return
}

// RightsizeMemoryMax sizes the memory of a service that may burst above
// its reservation (memory_max_mb): the reservation from its typical use
// (the 95th percentile), the limit from its peak, each with headroom. The
// reservation is what quotas and costs count, so a bursting service saves
// most by reserving what it usually uses.
func RightsizeMemoryMax(memMB, maxMB int, u SizeUsage) Resource {
	m := Resource{Reserved: memMB, ReservedMax: maxMB, Busy: u.MemP95, Peak: u.MemPeak, Suggested: memMB, SuggestedMax: maxMB, Verdict: SizeOK}
	if u.Hours < RightsizeMinHours {
		m.Verdict, m.Reason = SizeUnknown, fmt.Sprintf("%.0f hours of metrics; at least %d are needed", u.Hours, RightsizeMinHours)
		return m
	}
	wantRes := max(roundUp(u.MemP95*memHeadroom, 16), 16)
	wantMax := max(roundUp(u.MemPeak*memHeadroom, 16), wantRes)
	var under, over bool
	var why []string
	// The limit: from the peak; an OOM kill means the peak was cut short.
	switch {
	case u.OOMKills > 0:
		under, m.SuggestedMax = true, max(wantMax, roundUp(float64(maxMB)*1.5, 16))
		why = append(why, fmt.Sprintf("%d out-of-memory kills at the %d MB limit", u.OOMKills, maxMB))
	case u.MemPeak > float64(maxMB)*0.9:
		under, m.SuggestedMax = true, max(wantMax, roundUp(float64(maxMB)*1.25, 16))
		why = append(why, fmt.Sprintf("peaked at %.0f MB of the %d MB limit", u.MemPeak, maxMB))
	case float64(wantMax) < float64(maxMB)*overRatio && maxMB-wantMax >= minMemStep:
		over, m.SuggestedMax = true, wantMax
		why = append(why, fmt.Sprintf("peaked at %.0f MB of the %d MB limit", u.MemPeak, maxMB))
	}
	// The reservation: from typical use. Above it, the instance lives on
	// memory its node has to spare, and is the first killed when the node
	// runs short.
	switch {
	case u.MemP95 > float64(memMB):
		under, m.Suggested = true, max(wantRes, roundUp(float64(memMB)*1.25, 16))
		why = append(why, fmt.Sprintf("usually uses %.0f MB, above the %d MB reserved", u.MemP95, memMB))
	case float64(wantRes) < float64(memMB)*overRatio && memMB-wantRes >= minMemStep:
		over, m.Suggested = true, wantRes
		why = append(why, fmt.Sprintf("usually uses %.0f MB (95th percentile) of %d MB reserved", u.MemP95, memMB))
	}
	m.SuggestedMax = min(m.SuggestedMax, MemoryMaxLimitMB)
	m.Suggested = min(m.Suggested, m.SuggestedMax)
	switch {
	case under:
		m.Verdict = SizeUnder
	case over:
		m.Verdict = SizeOver
	}
	m.Reason = strings.Join(why, "; ")
	return m
}

// Verdict sums up a service: under wins over over (a too small
// reservation hurts, a too big one costs).
func Verdict(c, m Resource) string {
	switch {
	case c.Verdict == SizeUnknown:
		return SizeUnknown
	case c.Verdict == SizeUnder || m.Verdict == SizeUnder:
		return SizeUnder
	case c.Verdict == SizeOver || m.Verdict == SizeOver:
		return SizeOver
	}
	return SizeOK
}
