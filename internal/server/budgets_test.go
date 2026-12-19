package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestBudgetStatus(t *testing.T) {
	rep := &costReport{
		Pricing: &app.Pricing{Currency: "EUR"},
		Total:   &costEnv{Cost: &app.Cost{Total: 90}, RunningCost: &app.Cost{Total: 30}},
		Envs: map[string]*costEnv{
			"prod":    {Cost: &app.Cost{Total: 70}, RunningCost: &app.Cost{Total: 20}},
			"staging": {Cost: &app.Cost{Total: 20}},
		},
	}
	b := &app.Budget{Monthly: 100, Environments: map[string]float64{"prod": 50, "qa": 10}}
	st := budgetStatusOf(b, rep, "")
	if st.Currency != "EUR" || st.Basis != "reserved" || st.Project.Percent != 90 || st.Project.Reached != 80 {
		t.Fatalf("project %+v %+v", st, st.Project)
	}
	if l := st.Environments["prod"]; l.Percent != 140 || l.Reached != 100 || *l.Forecast != 70 {
		t.Fatalf("prod %+v", l)
	}
	if l := st.Environments["qa"]; *l.Forecast != 0 || l.Reached != 0 { // nothing runs there
		t.Fatalf("qa %+v", l)
	}
	if st := budgetStatusOf(b, rep, "prod"); st.Project != nil || len(st.Environments) != 1 {
		t.Fatalf("one environment %+v", st)
	}
	b.Basis = app.BudgetRunning
	st = budgetStatusOf(b, rep, "")
	if st.Project.Percent != 30 || st.Project.Reached != 0 || st.Environments["prod"].Percent != 40 {
		t.Fatalf("running %+v %+v", st.Project, st.Environments["prod"])
	}
	rep.Total.RunningCost = nil // no metrics
	if l := budgetStatusOf(b, rep, "").Project; l.Forecast != nil || l.Percent != 0 {
		t.Fatalf("without metrics %+v", l)
	}
}

func TestBudgetConditions(t *testing.T) {
	obs := []observation{
		{kind: "budget", target: "shop@80", name: "project shop", project: "shop", value: 90, detail: func(float64) string { return "d" }},
		{kind: "budget", target: "shop/prod@100", name: "environment shop/prod", project: "shop", env: "prod", value: 140},
	}
	conds := conditions(builtinRules(), obs)
	if len(conds) != 2 || conds[0].Key != "budget/shop@80" || conds[0].Detail != "d" || conds[0].For.Minutes() != 15 {
		t.Fatalf("%+v", conds)
	}
	// A rule scoped to an environment sees only that one.
	conds = conditions([]*store.AlertRule{{Name: "prod-budget", Kind: "budget", Environment: "prod"}}, obs)
	if len(conds) != 1 || conds[0].Key != "budget/shop/prod@100#prod-budget" {
		t.Fatalf("%+v", conds)
	}
}
