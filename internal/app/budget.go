package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Budget is a project's monthly cost budget (server/budgets.go): an amount
// for the whole project and/or per environment, in the cluster's pricing
// currency, compared with the cost estimate's monthly forecast. Each
// threshold (percent of a budget) that the forecast reaches is an alert of
// kind budget.
type Budget struct {
	Monthly      float64            `json:"monthly,omitempty"`      // the whole project; 0: none
	Environments map[string]float64 `json:"environments,omitempty"` // per environment
	// Basis: what the forecast is: "reserved" (default: what the running
	// instances and databases reserve) or "running" (what they use, from
	// the metrics).
	Basis      string `json:"basis,omitempty"`
	Thresholds []int  `json:"thresholds,omitempty"` // percent; default 80 and 100
}

// Budget bases.
const (
	BudgetReserved = "reserved"
	BudgetRunning  = "running"
)

// DefaultBudgetThresholds are the thresholds of a budget without any.
var DefaultBudgetThresholds = []int{80, 100}

// Normalize fills the defaults and sorts the thresholds.
func (b *Budget) Normalize() {
	if b == nil {
		return
	}
	if b.Basis == "" {
		b.Basis = BudgetReserved
	}
	if len(b.Thresholds) == 0 {
		b.Thresholds = slices.Clone(DefaultBudgetThresholds)
	}
	slices.Sort(b.Thresholds)
	b.Thresholds = slices.Compact(b.Thresholds)
	for e, v := range b.Environments {
		if v == 0 {
			delete(b.Environments, e)
		}
	}
	if len(b.Environments) == 0 {
		b.Environments = nil
	}
}

// Empty: no amount at all ({} removes a budget).
func (b *Budget) Empty() bool {
	return b == nil || (b.Monthly == 0 && len(b.Environments) == 0)
}

func (b *Budget) validate(envs []string) []error {
	if b == nil {
		return nil
	}
	var errs []error
	if b.Monthly < 0 || b.Monthly > 1e9 {
		errs = append(errs, errors.New("budget: monthly must be between 0 and 1000000000"))
	}
	for _, e := range slices.Sorted(maps.Keys(b.Environments)) {
		if !slices.Contains(envs, e) {
			errs = append(errs, fmt.Errorf("budget: no environment %q", e))
		}
		if v := b.Environments[e]; v < 0 || v > 1e9 {
			errs = append(errs, fmt.Errorf("budget: environment %s must be between 0 and 1000000000", e))
		}
	}
	if b.Empty() {
		errs = append(errs, errors.New("budget: set monthly or an environment's amount"))
	}
	if b.Basis != "" && b.Basis != BudgetReserved && b.Basis != BudgetRunning {
		errs = append(errs, errors.New("budget: basis is reserved or running"))
	}
	if len(b.Thresholds) > 5 {
		errs = append(errs, errors.New("budget: at most 5 thresholds"))
	}
	for _, t := range b.Thresholds {
		if t < 1 || t > 1000 {
			errs = append(errs, fmt.Errorf("budget: threshold %d%% is not between 1 and 1000", t))
		}
	}
	return errs
}
