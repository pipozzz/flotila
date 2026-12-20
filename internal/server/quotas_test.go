package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestQuotaExceededRules(t *testing.T) {
	obs := []observation{
		{kind: "quota_exceeded", target: "shop/volume_gb", name: "project shop", project: "shop", value: 93, detail: func(th float64) string { return "93%" }},
		{kind: "quota_exceeded", target: "blog/volume_gb", name: "project blog", project: "blog", value: 105, detail: func(th float64) string { return "105%" }},
	}
	// The built-in rule fires at 100%: only the project over its quota.
	var cs []condition
	for _, c := range conditions(builtinRules(), obs) {
		if c.Event == "quota_exceeded" {
			cs = append(cs, c)
		}
	}
	if len(cs) != 1 || cs[0].Key != "quota_exceeded/blog/volume_gb" || cs[0].Project != "blog" || cs[0].Detail != "105%" {
		t.Fatalf("built-in: %+v", cs)
	}
	// A rule at 90% warns before, scoped to a project.
	warn := &store.AlertRule{Name: "shop-quota", Kind: "quota_exceeded", Threshold: 90, Project: "shop"}
	cs = conditions([]*store.AlertRule{warn}, obs)
	if len(cs) != 1 || cs[0].Key != "quota_exceeded/shop/volume_gb#shop-quota" {
		t.Fatalf("warning rule: %+v", cs)
	}
}
