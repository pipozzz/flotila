package app

import (
	"math"
	"testing"
)

func TestSLOMath(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	// 99.9%: 0.1% of requests may fail. 10 of 10,000 failed: exactly the budget.
	if b := Burn(10, 10000, 99.9); !near(b, 1) {
		t.Fatalf("burn %v", b)
	}
	if l := BudgetLeft(10, 10000, 99.9); !near(l, 0) {
		t.Fatalf("left %v", l)
	}
	if l := BudgetLeft(2.5, 10000, 99.9); !near(l, 0.75) {
		t.Fatalf("left %v", l)
	}
	if l := BudgetLeft(30, 10000, 99.9); !near(l, -2) {
		t.Fatalf("overspent %v", l)
	}
	if !math.IsNaN(Burn(0, 0, 99.9)) || BudgetLeft(0, 0, 99) != 1 {
		t.Fatal("no requests")
	}
	// p95 under 300 ms: 5% may be slower. 72 of 100 slow in 5 minutes: 14.4x.
	if b := Burn(72, 1000, 95); !near(b, 1.44) {
		t.Fatalf("latency burn %v", b)
	}
	if m := MultiBurn(20, 15); m != 15 {
		t.Fatalf("multi %v", m)
	}
	if !math.IsNaN(MultiBurn(math.NaN(), 30)) {
		t.Fatal("multi without requests")
	}
}

func TestSLOValidate(t *testing.T) {
	web := func(o *SLO) *Service {
		return &Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, SLO: o}
	}
	for _, o := range []*SLO{
		{Availability: 99.9},
		{Window: "28d", Latency: &LatencySLO{Percentile: 95, Ms: 250}},
		{Availability: 99, Latency: &LatencySLO{Percentile: 99, Ms: 1000}},
	} {
		if errs := web(o).validateSLO(""); len(errs) > 0 {
			t.Errorf("%+v: %v", o, errs)
		}
	}
	for _, o := range []*SLO{
		{},
		{Availability: 100},
		{Availability: 30},
		{Window: "30d", Availability: 99},
		{Latency: &LatencySLO{Percentile: 95, Ms: 300}},
		{Latency: &LatencySLO{Percentile: 100, Ms: 250}},
	} {
		if errs := web(o).validateSLO(""); len(errs) == 0 {
			t.Errorf("%+v accepted", o)
		}
	}
	if errs := (&Service{Name: "w", SLO: &SLO{Availability: 99}}).validateSLO(""); len(errs) == 0 {
		t.Error("a service without domains accepted")
	}
	if (&SLO{Window: "28d"}).WindowDuration().Hours() != 672 || (*SLO)(nil).WindowName() != "7d" {
		t.Error("window")
	}
}
