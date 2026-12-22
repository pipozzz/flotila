package app

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// Idle apps (server/idle.go): an app nobody uses has had no edge
// requests (but from bots), no deploy and low CPU for the project's
// IdleDays. Each signal is idle, active or unknown (the central logs or
// the metrics are not there, or cover too little of the window); "none"
// when it does not apply (an app without domains has no requests to
// count). An app is idle only when every signal that applies is idle:
// an unknown one makes it unknown, never idle.

// DefaultIdleDays is the window when the project sets none.
const DefaultIdleDays = 14

// MaxIdleDays bounds a project's idle_days and the report's window.
const MaxIdleDays = 90

// Idle signal states.
const (
	IdleYes     = "idle"
	IdleActive  = "active"
	IdleUnknown = "unknown"
	IdleNone    = "none" // does not apply
)

// IdleSignal is one signal of an app's report.
type IdleSignal struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// IdleSignals are an app's signals.
type IdleSignals struct {
	Traffic IdleSignal `json:"traffic"`
	Deploys IdleSignal `json:"deploys"`
	CPU     IdleSignal `json:"cpu"`
}

// Status is the app's verdict: active when any signal is active, unknown
// when any is unknown, else idle.
func (s IdleSignals) Status() string {
	all := []IdleSignal{s.Traffic, s.Deploys, s.CPU}
	for _, x := range all {
		if x.State == IdleActive {
			return IdleActive
		}
	}
	for _, x := range all {
		if x.State == IdleUnknown {
			return IdleUnknown
		}
	}
	return IdleYes
}

// Reasons are the idle signals' details (what makes the app idle).
func (s IdleSignals) Reasons() []string {
	var out []string
	for _, x := range []IdleSignal{s.Traffic, s.Deploys, s.CPU} {
		if x.State == IdleYes {
			out = append(out, x.Detail)
		}
	}
	return out
}

func validIdleDays(d *int) error {
	if d != nil && (*d < 0 || *d > MaxIdleDays) {
		return fmt.Errorf("idle_days must be 0-%d (0: no app_idle events or digest section)", MaxIdleDays)
	}
	return nil
}

// IdleWindow is the project's idle window in days (DefaultIdleDays
// unless it sets one); notify is false when it turned the app_idle
// events and the digest section off (idle_days 0).
func (p *Project) IdleWindow() (days int, notify bool) {
	if p == nil || p.IdleDays == nil {
		return DefaultIdleDays, true
	}
	if *p.IdleDays == 0 {
		return DefaultIdleDays, false
	}
	return *p.IdleDays, true
}

// IdleCoverage is the share of the window a source must cover for its
// signal to count.
const IdleCoverage = 0.5

// covers: the source reaches far enough back.
func covers(coverDays float64, days int) bool {
	return coverDays >= float64(days)*IdleCoverage
}

func daysText(d float64) string {
	if d >= 10 {
		return fmt.Sprintf("%.0f", math.Floor(d))
	}
	return strconv.FormatFloat(math.Floor(d*10)/10, 'f', -1, 64)
}

// IdleTraffic judges the edge requests over the window. why: the logs
// cannot be read (""; they can); coverDays: how far back the edge's
// access lines go; humans: requests but those from bots.
func IdleTraffic(domains bool, why string, coverDays float64, days int, humans, bots int64) IdleSignal {
	switch {
	case !domains:
		return IdleSignal{IdleNone, "no domains: requests are not counted"}
	case why != "":
		return IdleSignal{IdleUnknown, why}
	case humans > 0:
		return IdleSignal{IdleActive, fmt.Sprintf("%d requests in %d days", humans, days)}
	case !covers(coverDays, days):
		return IdleSignal{IdleUnknown, fmt.Sprintf("the edge's access log reaches back %s of %d days", daysText(coverDays), days)}
	}
	over := fmt.Sprintf("%d days", days)
	if coverDays < float64(days) {
		over = fmt.Sprintf("the %s days the central logs keep", daysText(coverDays))
	}
	if bots > 0 {
		return IdleSignal{IdleYes, fmt.Sprintf("no requests but %d from bots in %s", bots, over)}
	}
	return IdleSignal{IdleYes, "no requests in " + over}
}

// IdleDeploys judges the last deploy (zero: none known).
func IdleDeploys(last, now time.Time, days int) IdleSignal {
	if last.IsZero() {
		return IdleSignal{IdleYes, "never deployed"}
	}
	ago := now.Sub(last)
	if ago < time.Duration(days)*24*time.Hour {
		return IdleSignal{IdleActive, "deployed " + agoText(ago)}
	}
	return IdleSignal{IdleYes, "last deployed " + agoText(ago)}
}

func agoText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "less than an hour ago"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// IdleCPULimit is the CPU (MHz, the app's busiest 5 minutes at the 95th
// percentile, all instances) at or below which an app counts as idle:
// 5% of what it reserves, at least 5 MHz.
func IdleCPULimit(reservedMHz int) float64 {
	return max(5, 0.05*float64(reservedMHz))
}

// IdleCPU judges the CPU over the window. why: the metrics cannot be
// read; coverDays: how far back they go; p95 (MHz) and hours (of the
// app's samples) nil/0 when it ran no instance; running: instances now.
func IdleCPU(why string, coverDays float64, days int, p95 *float64, hours float64, reservedMHz, running int) IdleSignal {
	switch {
	case why != "":
		return IdleSignal{IdleUnknown, why}
	case !covers(coverDays, days):
		return IdleSignal{IdleUnknown, fmt.Sprintf("the metrics history reaches back %s of %d days", daysText(coverDays), days)}
	case p95 == nil || hours == 0:
		if running > 0 {
			return IdleSignal{IdleUnknown, "no CPU samples of its instances yet"}
		}
		return IdleSignal{IdleYes, fmt.Sprintf("no instance ran in %d days", days)}
	}
	limit := IdleCPULimit(reservedMHz)
	if *p95 > limit {
		return IdleSignal{IdleActive, fmt.Sprintf("CPU %.0f MHz at the 95th percentile", *p95)}
	}
	return IdleSignal{IdleYes, fmt.Sprintf("CPU %.1f MHz at the 95th percentile (at most %.0f MHz counts as idle)", *p95, limit)}
}

// IdleSuggestions are what to do with an idle app: sleep_after for a
// web service that could sleep (a domain of its own, no path, not
// already sleeping), pause, delete.
func IdleSuggestions(a *App) []string {
	var out []string
	for _, sv := range a.Services {
		if len(sv.Domains) > 0 && sv.TCPPort == 0 && sv.UDPPort == 0 && sv.Path == "" && sv.SleepAfter == "" {
			out = append(out, "sleep_after")
			break
		}
	}
	if !a.IsPaused() {
		out = append(out, "pause")
	}
	return append(out, "delete")
}
