package app

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Cost anomalies (server/costanomalies.go): the cost of the last 24 hours
// of a project and of each of its apps and databases, against the median
// of the 14 days of 24 hours before, from the hourly cost samples the
// monthly cost reports take. A finding is both more than
// CostAnomalyFactor times the median and at least the project's
// costs.anomalies.min_daily more a day.

// CostSettings is a project's cost settings (Project.Costs).
type CostSettings struct {
	Anomalies *CostAnomalyPolicy `json:"anomalies,omitempty"`
}

// CostAnomalyPolicy: anomaly detection on (Enabled nil: on) and the least
// daily change a finding needs (MinDaily nil: DefaultCostAnomalyMinDaily),
// in the pricing currency.
type CostAnomalyPolicy struct {
	Enabled  *bool    `json:"enabled,omitempty"`
	MinDaily *float64 `json:"min_daily,omitempty"`
}

const (
	// CostAnomalyFactor: the last 24 h cost more than this many times the
	// median day.
	CostAnomalyFactor = 1.5
	// DefaultCostAnomalyMinDaily: the least daily change by default.
	DefaultCostAnomalyMinDaily = 1.0
	// CostAnomalyDays: the days of the baseline.
	CostAnomalyDays = 14
	// CostAnomalyMinDays: baseline days with samples needed to judge.
	CostAnomalyMinDays = 7
	// costWindowMinHours: a day with fewer hourly samples is left out.
	costWindowMinHours = 12
)

// Empty: nothing set ({} removes the settings).
func (c *CostSettings) Empty() bool {
	return c == nil || c.Anomalies == nil || (c.Anomalies.Enabled == nil && c.Anomalies.MinDaily == nil)
}

// Validate checks the settings.
func (c *CostSettings) Validate() error {
	if c == nil || c.Anomalies == nil || c.Anomalies.MinDaily == nil {
		return nil
	}
	if v := *c.Anomalies.MinDaily; v < 0 || v > 1e6 {
		return errors.New("costs.anomalies.min_daily must be between 0 and 1000000")
	}
	return nil
}

// CostAnomalySettings is whether the project's anomalies are judged and
// the least daily change.
func (p *Project) CostAnomalySettings() (enabled bool, minDaily float64) {
	enabled, minDaily = true, DefaultCostAnomalyMinDaily
	if p == nil || p.Costs == nil || p.Costs.Anomalies == nil {
		return
	}
	a := p.Costs.Anomalies
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	if a.MinDaily != nil {
		minDaily = *a.MinDaily
	}
	return
}

// CostHour is one hourly sample: each app's and database's monthly cost
// rate and instances at that hour.
type CostHour struct {
	At    time.Time
	Items map[string]CostHourItem
}

// CostHourItem is an app or database in a sample.
type CostHourItem struct {
	Cost      float64 // the reserved monthly rate
	Instances float64
}

// CostAnomaly is a finding: the project's (ID empty) or an app's or
// database's last 24 hours against the median day before.
type CostAnomaly struct {
	ID          string  `json:"id,omitempty"`
	Kind        string  `json:"kind"` // project | app | database
	Environment string  `json:"environment,omitempty"`
	Daily       float64 `json:"daily"`    // the last 24 h
	Baseline    float64 `json:"baseline"` // the median day before
	Factor      float64 `json:"factor,omitempty"`
	// Cause: new (no cost before), instances (more of them), resources
	// (each costs more: bigger reservations or prices); the project's is
	// its biggest contributor's.
	Cause  string `json:"cause"`
	Detail string `json:"detail"`
}

// CostAnomalyReport is what the samples show.
type CostAnomalyReport struct {
	At       time.Time `json:"at"`       // the newest sample
	Days     int       `json:"days"`     // baseline days with samples
	Ready    bool      `json:"ready"`    // enough of them to judge
	Daily    float64   `json:"daily"`    // the project's last 24 h
	Baseline float64   `json:"baseline"` // its median day
	// Series: the project's cost per day of 24 h, oldest first (null: too
	// few samples that day); the last is the last 24 h.
	Series    []*float64    `json:"series"`
	Anomalies []CostAnomaly `json:"anomalies"`
}

// costWindows sums the samples into days of 24 hours back from the newest
// sample: per window the samples and per item the cost and instances.
type costWindow struct {
	hours int
	cost  map[string]float64
	inst  map[string]float64
}

// DetectCostAnomalies judges the samples. kinds and envs name the items
// (by ID); cur is the currency for the details.
func DetectCostAnomalies(hours []CostHour, kinds, envs map[string]string, minDaily float64, cur string) CostAnomalyReport {
	rep := CostAnomalyReport{Anomalies: []CostAnomaly{}}
	if len(hours) == 0 {
		return rep
	}
	for _, h := range hours {
		if h.At.After(rep.At) {
			rep.At = h.At
		}
	}
	win := make([]costWindow, CostAnomalyDays+1)
	for i := range win {
		win[i] = costWindow{cost: map[string]float64{}, inst: map[string]float64{}}
	}
	ids := map[string]bool{}
	for _, h := range hours {
		k := int(rep.At.Sub(h.At) / (24 * time.Hour))
		if k < 0 || k > CostAnomalyDays {
			continue
		}
		w := &win[k]
		w.hours++
		for id, it := range h.Items {
			w.cost[id] += it.Cost
			w.inst[id] += it.Instances
			ids[id] = true
		}
	}
	day := func(w costWindow, id string) float64 { // a day's cost of one item, or the project's ("")
		var sum float64
		if id == "" {
			for _, v := range w.cost {
				sum += v
			}
		} else {
			sum = w.cost[id]
		}
		return sum / float64(w.hours) * 24 / HoursPerMonth
	}
	ok := func(k int) bool { return win[k].hours >= costWindowMinHours }
	rep.Series = make([]*float64, CostAnomalyDays+1)
	for k := range win {
		if ok(k) {
			v := round2(day(win[k], ""))
			rep.Series[CostAnomalyDays-k] = &v
		}
	}
	var base []int // baseline windows with samples
	for k := 1; k <= CostAnomalyDays; k++ {
		if ok(k) {
			base = append(base, k)
		}
	}
	rep.Days = len(base)
	rep.Ready = ok(0) && len(base) >= CostAnomalyMinDays
	if !ok(0) {
		return rep
	}
	baseline := func(id string) (float64, float64) { // median day's cost and instances
		var c, n []float64
		for _, k := range base {
			c = append(c, day(win[k], id))
			n = append(n, win[k].inst[id]/float64(win[k].hours))
		}
		return median(c), median(n)
	}
	rep.Daily = round2(day(win[0], ""))
	pb, _ := baseline("")
	rep.Baseline = round2(pb)
	if !rep.Ready {
		return rep
	}
	money := func(v float64) string { return fmt.Sprintf("%.2f %s", v, cur) }
	type item struct {
		a    CostAnomaly
		d, b float64 // unrounded
	}
	var items []item
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		d := day(win[0], id)
		b, bn := baseline(id)
		n := win[0].inst[id] / float64(win[0].hours)
		a := CostAnomaly{ID: id, Kind: cmp.Or(kinds[id], "app"), Environment: envs[id], Daily: round2(d), Baseline: round2(b)}
		if b > 0 {
			a.Factor = round2(d / b)
		}
		seen := false // any cost in the baseline days
		for _, k := range base {
			seen = seen || win[k].cost[id] > 0
		}
		switch {
		case !seen:
			a.Cause, a.Detail = "new", fmt.Sprintf("new: %s a day, nothing in the %d days before", money(d), len(base))
		case bn > 0 && n > bn*1.2:
			a.Cause, a.Detail = "instances", fmt.Sprintf("instances %s → %s: %s a day, usually %s", num(bn), num(n), money(d), money(b))
		default:
			a.Cause, a.Detail = "resources", fmt.Sprintf("the same instances reserve more (or the prices changed): %s a day, usually %s", money(d), money(b))
		}
		items = append(items, item{a, d, b})
	}
	// The biggest increases first (the loop keeps the first ones).
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(y.d-y.b, x.d-x.b) })
	judge := func(d, b float64) bool { return d > CostAnomalyFactor*b && d-b >= minDaily }
	if judge(day(win[0], ""), pb) {
		a := CostAnomaly{Kind: "project", Daily: rep.Daily, Baseline: rep.Baseline}
		if pb > 0 {
			a.Factor = round2(rep.Daily / pb)
		}
		var parts []string
		for _, t := range items[:min(3, len(items))] {
			if t.d-t.b <= 0 {
				break
			}
			if a.Cause == "" {
				a.Cause = t.a.Cause
			}
			parts = append(parts, fmt.Sprintf("%s +%s (%s)", strings.ReplaceAll(t.a.ID, Sep, "/"), money(t.d-t.b), t.a.Cause))
		}
		a.Cause = cmp.Or(a.Cause, "resources")
		a.Detail = fmt.Sprintf("%s a day, usually %s", money(rep.Daily), money(pb))
		if len(parts) > 0 {
			a.Detail += "; mostly " + strings.Join(parts, ", ")
		}
		rep.Anomalies = append(rep.Anomalies, a)
	}
	for _, t := range items {
		if judge(t.d, t.b) {
			rep.Anomalies = append(rep.Anomalies, t.a)
		}
	}
	return rep
}

func num(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%.1f", v)
}
