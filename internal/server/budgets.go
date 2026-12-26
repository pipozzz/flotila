package server

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// Cost budgets: a project's monthly budget (app.Budget), for the whole
// project and/or per environment, against the cost estimate's monthly
// forecast (server/costs.go): what the running instances and databases
// reserve now, or what they use, as a month. Each threshold the forecast
// reaches is an observation of the alert kind budget (target
// <project>[/<environment>]@<threshold>), so rules, channels, silences and
// history apply as to any alert, and it resolves when the forecast falls
// below.

// budgetLine is one budget against its forecast.
type budgetLine struct {
	Budget   float64  `json:"budget"`
	Forecast *float64 `json:"forecast,omitempty"` // absent: basis running without metrics
	Percent  float64  `json:"percent"`            // of the budget, rounded to 0.1
	Reached  int      `json:"reached,omitempty"`  // the highest threshold reached
}

type budgetStatus struct {
	Currency     string                 `json:"currency"`
	Basis        string                 `json:"basis"`
	Thresholds   []int                  `json:"thresholds"`
	Project      *budgetLine            `json:"project,omitempty"`
	Environments map[string]*budgetLine `json:"environments,omitempty"`
}

// budgetLineOf compares a budget with a scope's costs.
func budgetLineOf(b *app.Budget, amount float64, c *costEnv) *budgetLine {
	l := &budgetLine{Budget: amount}
	var cost *app.Cost
	if c != nil {
		cost = c.Cost
		if b.Basis == app.BudgetRunning {
			cost = c.RunningCost
		}
	} else {
		cost = &app.Cost{} // nothing runs there
	}
	if cost == nil {
		return l
	}
	f := cost.Total
	l.Forecast = &f
	if amount > 0 {
		l.Percent = math.Round(f/amount*1000) / 10
	}
	for _, t := range b.Thresholds {
		if l.Percent >= float64(t) {
			l.Reached = t
		}
	}
	return l
}

// budgetStatusOf is the project's budget against rep (env: only that
// environment's).
func budgetStatusOf(b *app.Budget, rep *costReport, env string) *budgetStatus {
	b.Normalize()
	st := &budgetStatus{Basis: b.Basis, Thresholds: b.Thresholds}
	if rep.Pricing != nil {
		st.Currency = rep.Pricing.Currency
	}
	if b.Monthly > 0 && env == "" {
		st.Project = budgetLineOf(b, b.Monthly, rep.Total)
	}
	for e, amount := range b.Environments {
		if env != "" && e != env {
			continue
		}
		if st.Environments == nil {
			st.Environments = map[string]*budgetLine{}
		}
		st.Environments[e] = budgetLineOf(b, amount, rep.Envs[e])
	}
	return st
}

// budgetCache keeps the budget observations for a while: they need a
// Nomad job summary per app and the metrics, and costs move slowly.
type budgetCache struct {
	budgetMu  sync.Mutex
	budgetAt  time.Time
	budgetObs []observation
	budgetErr error
}

const budgetEvery = 5 * time.Minute

// budgetObservations are the thresholds the projects' forecasts reach.
func (s *Server) budgetObservations(now time.Time) ([]observation, error) {
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	if !s.budgetAt.IsZero() && now.Sub(s.budgetAt) < budgetEvery {
		return s.budgetObs, s.budgetErr
	}
	s.budgetObs, s.budgetErr = s.computeBudgetObservations()
	s.budgetAt = now
	return s.budgetObs, s.budgetErr
}

func (s *Server) computeBudgetObservations() ([]observation, error) {
	projects, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, p := range projects {
		name := p.Name
		if p.Budget == nil || p.IsArchived() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		rep, err := s.projectCosts(ctx, name, "")
		cancel()
		if err != nil {
			return nil, err
		}
		if rep.Pricing == nil {
			return nil, nil // no prices: no costs to compare
		}
		if p.Budget.Basis == app.BudgetRunning && rep.RunningErr != nil {
			return nil, fmt.Errorf("budget of %s: %w", name, rep.RunningErr)
		}
		st := budgetStatusOf(p.Budget, rep, "")
		cur := st.Currency
		add := func(scope, env string, l *budgetLine) {
			if l == nil || l.Forecast == nil {
				return
			}
			for _, t := range st.Thresholds {
				if l.Percent < float64(t) {
					continue
				}
				what, f := "project "+name, *l.Forecast
				if env != "" {
					what = "environment " + name + "/" + env
				}
				out = append(out, observation{kind: "budget", target: fmt.Sprintf("%s@%d", scope, t), name: what, project: name, env: env,
					value: l.Percent, detail: func(float64) string {
						return fmt.Sprintf("the %s cost forecast of %s is %.2f %s a month, %.0f%% of its %.2f %s budget (threshold %d%%)",
							st.Basis, what, f, cur, l.Percent, l.Budget, cur, t)
					}})
			}
		}
		add(name, "", st.Project)
		for _, e := range slices.Sorted(maps.Keys(st.Environments)) {
			add(name+"/"+e, e, st.Environments[e])
		}
	}
	return out, nil
}
