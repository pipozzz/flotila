package app

import (
	"strings"
	"testing"
	"time"
)

// series builds hourly samples over days, newest last: rate(hour index
// back from now, item) gives an item's monthly rate and instances.
func costSeries(days int, at func(back int) map[string]CostHourItem) []CostHour {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var out []CostHour
	for back := days*24 - 1; back >= 0; back-- {
		out = append(out, CostHour{At: now.Add(-time.Duration(back) * time.Hour), Items: at(back)})
	}
	return out
}

var costKinds = map[string]string{"p--prod--db": "database"}

func steady(back int) map[string]CostHourItem {
	return map[string]CostHourItem{"p--prod--web": {Cost: 73, Instances: 2}, "p--prod--db": {Cost: 36.5, Instances: 1}}
}

func TestCostAnomalySteady(t *testing.T) {
	r := DetectCostAnomalies(costSeries(15, steady), costKinds, nil, 1, "EUR")
	if !r.Ready || r.Days != 14 || len(r.Anomalies) != 0 {
		t.Fatalf("steady: %+v", r)
	}
	if r.Daily != 3.6 || r.Baseline != 3.6 { // (73+36.5)*24/730
		t.Fatalf("daily %v baseline %v", r.Daily, r.Baseline)
	}
	if len(r.Series) != 15 || r.Series[14] == nil || *r.Series[14] != 3.6 {
		t.Fatalf("series %v", r.Series)
	}
}

func TestCostAnomalyStepInstances(t *testing.T) {
	// The web service went from 2 to 6 instances 30 hours ago.
	r := DetectCostAnomalies(costSeries(15, func(back int) map[string]CostHourItem {
		m := steady(back)
		if back < 30 {
			m["p--prod--web"] = CostHourItem{Cost: 219, Instances: 6}
		}
		return m
	}), costKinds, nil, 1, "EUR")
	if len(r.Anomalies) != 2 {
		t.Fatalf("step: %+v", r.Anomalies)
	}
	p, w := r.Anomalies[0], r.Anomalies[1]
	if p.Kind != "project" || p.Cause != "instances" || !strings.Contains(p.Detail, "p/prod/web") {
		t.Fatalf("project: %+v", p)
	}
	if w.ID != "p--prod--web" || w.Cause != "instances" || w.Factor != 3 || !strings.Contains(w.Detail, "2 → 6") {
		t.Fatalf("web: %+v", w)
	}
}

func TestCostAnomalySpikeResources(t *testing.T) {
	// A spike in the last few hours: the database got much bigger.
	r := DetectCostAnomalies(costSeries(15, func(back int) map[string]CostHourItem {
		m := steady(back)
		if back < 6 {
			m["p--prod--db"] = CostHourItem{Cost: 730, Instances: 1}
		}
		return m
	}), costKinds, nil, 1, "EUR")
	var db *CostAnomaly
	for i := range r.Anomalies {
		if r.Anomalies[i].ID == "p--prod--db" {
			db = &r.Anomalies[i]
		}
	}
	if db == nil || db.Cause != "resources" || db.Kind != "database" {
		t.Fatalf("spike: %+v", r.Anomalies)
	}
	// The same change under a high minimum daily change is no finding.
	r = DetectCostAnomalies(costSeries(15, func(back int) map[string]CostHourItem {
		m := steady(back)
		if back < 6 {
			m["p--prod--db"] = CostHourItem{Cost: 730, Instances: 1}
		}
		return m
	}), costKinds, nil, 100, "EUR")
	if len(r.Anomalies) != 0 {
		t.Fatalf("min daily: %+v", r.Anomalies)
	}
}

func TestCostAnomalyNewApp(t *testing.T) {
	r := DetectCostAnomalies(costSeries(15, func(back int) map[string]CostHourItem {
		m := steady(back)
		if back < 20 {
			m["p--prod--batch"] = CostHourItem{Cost: 146, Instances: 1}
		}
		return m
	}), costKinds, nil, 1, "EUR")
	var found bool
	for _, a := range r.Anomalies {
		if a.ID == "p--prod--batch" {
			found = a.Cause == "new" && a.Baseline == 0
		}
		if a.Kind == "project" && a.Cause != "new" {
			t.Fatalf("project cause: %+v", a)
		}
	}
	if !found {
		t.Fatalf("new app: %+v", r.Anomalies)
	}
}

func TestCostAnomalyTooLittleHistory(t *testing.T) {
	r := DetectCostAnomalies(costSeries(5, func(back int) map[string]CostHourItem {
		m := steady(back)
		if back < 24 {
			m["p--prod--web"] = CostHourItem{Cost: 730, Instances: 20}
		}
		return m
	}), costKinds, nil, 1, "EUR")
	if r.Ready || len(r.Anomalies) != 0 || r.Days != 4 {
		t.Fatalf("young project: %+v", r)
	}
	if r := DetectCostAnomalies(nil, nil, nil, 1, ""); r.Ready || r.Anomalies == nil {
		t.Fatalf("empty: %+v", r)
	}
}

func TestCostSettings(t *testing.T) {
	var p *Project
	if on, m := p.CostAnomalySettings(); !on || m != 1 {
		t.Fatal("defaults")
	}
	off, v := false, 5.0
	p = &Project{Costs: &CostSettings{Anomalies: &CostAnomalyPolicy{Enabled: &off, MinDaily: &v}}}
	if on, m := p.CostAnomalySettings(); on || m != 5 {
		t.Fatal("set")
	}
	bad := -1.0
	if (&CostSettings{Anomalies: &CostAnomalyPolicy{MinDaily: &bad}}).Validate() == nil {
		t.Fatal("negative accepted")
	}
	if !(&CostSettings{}).Empty() || p.Costs.Empty() {
		t.Fatal("empty")
	}
}

func TestCostAnomalyBackNotNew(t *testing.T) {
	// A batch app ran on 3 of the 14 days before (median 0): not new.
	r := DetectCostAnomalies(costSeries(15, func(back int) map[string]CostHourItem {
		m := steady(back)
		if d := back / 24; d == 0 || d == 3 || d == 7 || d == 11 {
			m["p--prod--batch"] = CostHourItem{Cost: 146, Instances: 1}
		}
		return m
	}), costKinds, nil, 1, "EUR")
	for _, a := range r.Anomalies {
		if a.ID == "p--prod--batch" && a.Cause != "new" {
			return
		}
	}
	t.Fatalf("batch: %+v", r.Anomalies)
}
