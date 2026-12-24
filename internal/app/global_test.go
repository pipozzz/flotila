package app

import (
	"strings"
	"testing"
)

func TestGlobalModeValidate(t *testing.T) {
	base := func() *App {
		a := &App{ID: "ops--prod--agent", Project: "ops", Environment: "prod", Name: "agent", Image: "acme/agent:1",
			Services: []Service{{Name: "shipper", Mode: ModeGlobal}}}
		return a
	}
	a := base()
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatalf("plain global service: %v", err)
	}
	if a.Services[0].Count != 1 || !a.Global() {
		t.Errorf("count %d global %v", a.Services[0].Count, a.Global())
	}
	r := &App{Services: []Service{{Name: "web", Mode: ModeReplicated}}}
	r.Services[0].normalizeMode()
	if r.Services[0].Mode != "" || r.Global() {
		t.Errorf("replicated mode stored as %q", r.Services[0].Mode)
	}
	for name, tc := range map[string]struct {
		edit func(*Service)
		want string
	}{
		"mode":      {func(s *Service) { s.Mode = "daemon" }, "mode must be replicated or global"},
		"count":     {func(s *Service) { s.Count = 3 }, "count: not with mode global"},
		"autoscale": {func(s *Service) { s.Port = 8080; s.Autoscale = &Autoscale{Min: 1, Max: 3, CPU: 70} }, "autoscale: not with mode global"},
		"schedule":  {func(s *Service) { s.Schedule = []ScaleEntry{{Cron: "0 8 * * *", Count: new(2)}} }, "schedule: not with mode global"},
		"sleep":     {func(s *Service) { s.Port = 8080; s.Domains = []string{"a.example.com"}; s.SleepAfter = "30m" }, "sleep_after: not with mode global"},
		"canary":    {func(s *Service) { s.Port = 8080; s.Deploy = &DeployStrategy{Strategy: StrategyCanary} }, "deploy.strategy canary: not with mode global"},
		"volumes":   {func(s *Service) { s.Volumes = []Volume{{Name: "data", Path: "/data"}} }, "volumes: not with mode global"},
		"prefer":    {func(s *Service) { s.Placement = &Placement{Pool: "edge", Prefer: true} }, "placement.prefer: not with mode global"},
		"spread":    {func(s *Service) { s.Placement = &Placement{Spread: "zone"} }, "placement.spread: not with mode global"},
	} {
		a := base()
		tc.edit(&a.Services[0])
		a.Defaults()
		if err := a.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	mixed := base()
	mixed.Services = append(mixed.Services, Service{Name: "web", Port: 8080})
	mixed.Defaults()
	if err := mixed.Validate(); err == nil || !strings.Contains(err.Error(), "all global or all replicated") {
		t.Errorf("mixed modes: %v", err)
	}
	// Quotas count one instance per node the server found.
	a = base()
	a.Defaults()
	a.GlobalNodes = map[string]int{"shipper": 4}
	if u := AppUsage(a); u.CPU != 4*a.Services[0].GroupCPU() {
		t.Errorf("usage %+v", u)
	}
}
