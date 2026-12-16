package app

import (
	"strings"
	"testing"
)

func TestDeployStrategy(t *testing.T) {
	w := func(n int) *int { return &n }
	sv := func(d *DeployStrategy) *Service {
		return &Service{Name: "web", Port: 80, Health: "/", Count: 2, CPU: 100, MemoryMB: 64, Deploy: d}
	}
	for _, d := range []*DeployStrategy{nil, {}, {Strategy: "rolling"}, {Strategy: "canary"}, {Strategy: "canary", Weight: w(0), AutoPromote: 300},
		{Strategy: "blue_green", Weight: w(100)}} {
		if errs := sv(d).validate(); len(errs) > 0 {
			t.Errorf("%+v: %v", d, errs)
		}
	}
	for d, want := range map[*DeployStrategy]string{
		{Strategy: "red_black"}:                "strategy",
		{Strategy: "canary", Weight: w(101)}:   "percentage",
		{Strategy: "canary", Weight: w(-1)}:    "percentage",
		{Strategy: "canary", AutoPromote: 10}:  "30 to 86400",
		{Strategy: "rolling", Weight: w(5)}:    "for canary",
		{Strategy: "rolling", AutoPromote: 60}: "for canary",
	} {
		errs := sv(d).validate()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%+v: %v, want %q", d, errs, want)
		}
	}
	vol := sv(&DeployStrategy{Strategy: "canary"})
	vol.Count, vol.Volumes = 1, []Volume{{Name: "data", Path: "/data"}}
	if errs := vol.validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "volumes") {
		t.Errorf("volumes: %v", errs)
	}
	if n := sv(&DeployStrategy{Strategy: "canary"}).CanaryWeight(); n != 10 {
		t.Errorf("canary default weight %d", n)
	}
	if n := sv(&DeployStrategy{Strategy: "blue_green"}).CanaryWeight(); n != 0 {
		t.Errorf("blue-green default weight %d", n)
	}
	if sv(nil).Staged() || sv(&DeployStrategy{Strategy: "rolling"}).Staged() || !sv(&DeployStrategy{Strategy: "blue_green"}).Staged() {
		t.Error("Staged")
	}
}
