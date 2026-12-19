package app

import (
	"slices"
	"strings"
	"testing"
)

func TestBudget(t *testing.T) {
	b := &Budget{Monthly: 100, Environments: map[string]float64{"prod": 60, "staging": 0}, Thresholds: []int{100, 50, 100}}
	b.Normalize()
	if b.Basis != BudgetReserved || !slices.Equal(b.Thresholds, []int{50, 100}) || len(b.Environments) != 1 {
		t.Fatalf("normalized %+v", b)
	}
	if errs := b.validate([]string{"prod"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	for bad, want := range map[*Budget]string{
		{Monthly: -1}: "monthly",
		{Environments: map[string]float64{"qa": 5}}: `no environment "qa"`,
		{}:                                 "set monthly",
		{Monthly: 5, Basis: "used"}:        "basis",
		{Monthly: 5, Thresholds: []int{0}}: "threshold 0%",
		{Monthly: 5, Thresholds: []int{1, 2, 3, 4, 5, 6}}: "at most 5",
	} {
		errs := bad.validate([]string{"prod"})
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%+v: %v, want %s", bad, errs, want)
		}
	}
	var none *Budget
	if !none.Empty() || none.validate(nil) != nil {
		t.Fatal("nil budget")
	}
}
