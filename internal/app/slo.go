package app

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// SLO is a web service's service level objectives, measured at the edge:
// availability (the share of requests not answered with 5xx) and latency
// (the share of requests faster than ms, as a percentile: p95 under 300
// ms = 95% of requests faster than 300 ms), over a rolling window. The
// error budget is what the objective leaves (99.9%: 0.1% of the requests);
// alerts fire when it burns too fast (server/slo.go).
type SLO struct {
	// Window: 7d or 28d (default 7d; a 28d window needs the metrics
	// Prometheus to keep 28 days).
	Window       string      `json:"window,omitempty"`
	Availability float64     `json:"availability,omitempty"` // percent, e.g. 99.9
	Latency      *LatencySLO `json:"latency,omitempty"`
}

// LatencySLO: the Percentile-th percentile of the response time under Ms.
type LatencySLO struct {
	Percentile float64 `json:"percentile"` // 95 or 99 (or 50-99.99)
	Ms         int     `json:"ms"`         // one of LatencyBounds
}

// LatencyBounds are the edge's histogram buckets (Caddy's, Prometheus's
// defaults) in ms: a latency objective counts requests under one of them.
var LatencyBounds = []int{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

// SLOWindows are the windows an SLO can be measured over.
var SLOWindows = []string{"7d", "28d"}

// WindowDuration is the SLO's window.
func (s *SLO) WindowDuration() time.Duration {
	if s != nil && s.Window == "28d" {
		return 28 * 24 * time.Hour
	}
	return 7 * 24 * time.Hour
}

// WindowName is Window with the default.
func (s *SLO) WindowName() string {
	if s != nil && s.Window != "" {
		return s.Window
	}
	return "7d"
}

func (sv *Service) validateSLO(pre string) []error {
	o := sv.SLO
	if o == nil {
		return nil
	}
	pre += "slo: "
	var errs []error
	if len(sv.Domains) == 0 {
		errs = append(errs, errors.New(pre+"the service needs a domain: objectives are measured at the edge"))
	}
	if o.Window != "" && !slices.Contains(SLOWindows, o.Window) {
		errs = append(errs, errors.New(pre+"window: 7d or 28d"))
	}
	if o.Availability == 0 && o.Latency == nil {
		errs = append(errs, errors.New(pre+"availability or latency (or both)"))
	}
	if o.Availability != 0 && (o.Availability < 50 || o.Availability >= 100) {
		errs = append(errs, errors.New(pre+"availability: a percent from 50 to below 100, e.g. 99.9"))
	}
	if l := o.Latency; l != nil {
		if l.Percentile < 50 || l.Percentile >= 100 {
			errs = append(errs, errors.New(pre+"latency.percentile: 50 to below 100, e.g. 95 or 99"))
		}
		if !slices.Contains(LatencyBounds, l.Ms) {
			errs = append(errs, fmt.Errorf("%slatency.ms: one of %v (the edge's histogram buckets)", pre, LatencyBounds))
		}
	}
	return errs
}

// Burn is how fast a window used the budget: its bad share over what the
// objective allows (1 = exactly the budget over the whole SLO window).
// NaN without requests.
func Burn(bad, total, objective float64) float64 {
	if total <= 0 || objective >= 100 {
		return math.NaN()
	}
	return (bad / total) / (1 - objective/100)
}

// BudgetLeft is the share of the window's error budget not used yet (1:
// all of it, 0: used up, below 0: overspent). 1 without requests.
func BudgetLeft(bad, total, objective float64) float64 {
	b := Burn(bad, total, objective)
	if math.IsNaN(b) {
		return 1
	}
	return 1 - b
}

// Burn-rate alerts over two windows each (the long one says it is
// serious, the short one that it is still going on): fast 1h and 5m at
// 14.4 (2% of a 30-day budget in an hour), slow 6h and 30m at 6 (5% in 6
// hours).
const (
	FastBurn = 14.4
	SlowBurn = 6.0
)

// BurnWindows: long and short window of the fast and the slow alert.
var BurnWindows = map[string][2]string{"fast": {"1h", "5m"}, "slow": {"6h", "30m"}}

// MultiBurn is the burn rate a multi-window alert compares with its
// threshold: both windows must burn that fast, so the lower of the two
// (NaN when either has no requests).
func MultiBurn(long, short float64) float64 {
	if math.IsNaN(long) || math.IsNaN(short) {
		return math.NaN()
	}
	return math.Min(long, short)
}
