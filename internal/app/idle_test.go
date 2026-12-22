package app

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIdleSignals(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	p := func(f float64) *float64 { return &f }
	cases := []struct {
		name string
		sig  IdleSignals
		want string
	}{
		{"all idle", IdleSignals{
			IdleTraffic(true, "", 14, 14, 0, 3),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1.2), 300, 200, 1)}, IdleYes},
		{"worker without domains", IdleSignals{
			IdleTraffic(false, "", 0, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1), 300, 200, 1)}, IdleYes},
		{"requests", IdleSignals{
			IdleTraffic(true, "", 14, 14, 5, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1), 300, 200, 1)}, IdleActive},
		{"deployed lately", IdleSignals{
			IdleTraffic(true, "", 14, 14, 0, 0),
			IdleDeploys(now.Add(-2*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1), 300, 200, 1)}, IdleActive},
		{"busy CPU", IdleSignals{
			IdleTraffic(false, "", 0, 14, 0, 0),
			IdleDeploys(time.Time{}, now, 14),
			IdleCPU("", 15, 14, p(40), 300, 200, 1)}, IdleActive},
		{"no logs", IdleSignals{
			IdleTraffic(true, "central logs are not running", 0, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1), 300, 200, 1)}, IdleUnknown},
		{"no metrics", IdleSignals{
			IdleTraffic(true, "", 14, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("prometheus is not running", 0, 14, nil, 0, 200, 1)}, IdleUnknown},
		{"logs too short", IdleSignals{
			IdleTraffic(true, "", 3, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, p(1), 300, 200, 1)}, IdleUnknown},
		{"metrics too short", IdleSignals{
			IdleTraffic(false, "", 0, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 2, 14, p(1), 30, 200, 1)}, IdleUnknown},
		{"scaled to zero", IdleSignals{
			IdleTraffic(false, "", 0, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, nil, 0, 200, 0)}, IdleYes},
		{"running without samples", IdleSignals{
			IdleTraffic(false, "", 0, 14, 0, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 15, 14, nil, 0, 200, 2)}, IdleUnknown},
		// Requests count even when the logs are short: active is active.
		{"requests, short logs", IdleSignals{
			IdleTraffic(true, "", 1, 14, 2, 0),
			IdleDeploys(now.Add(-30*24*time.Hour), now, 14),
			IdleCPU("", 1, 14, nil, 0, 200, 1)}, IdleActive},
	}
	for _, c := range cases {
		if got := c.sig.Status(); got != c.want {
			t.Errorf("%s: %s, want %s (%+v)", c.name, got, c.want, c.sig)
		}
	}
	s := IdleSignals{IdleTraffic(true, "", 7, 14, 0, 4), IdleDeploys(now.Add(-40*24*time.Hour), now, 14), IdleCPU("", 15, 14, p(2), 300, 200, 1)}
	r := s.Reasons()
	if len(r) != 3 || r[0] != "no requests but 4 from bots in the 7 days the central logs keep" || r[1] != "last deployed 40 days ago" || !strings.HasPrefix(r[2], "CPU 2.0 MHz") {
		t.Errorf("reasons %q", r)
	}
}

func TestIdleCPULimit(t *testing.T) {
	if IdleCPULimit(0) != 5 || IdleCPULimit(200) != 10 || IdleCPULimit(2000) != 100 {
		t.Error(IdleCPULimit(0), IdleCPULimit(200), IdleCPULimit(2000))
	}
}

func TestIdleSuggestions(t *testing.T) {
	web := &App{Services: []Service{{Name: "web", Domains: []string{"a.example.com"}}}}
	if got := IdleSuggestions(web); !slices.Equal(got, []string{"sleep_after", "pause", "delete"}) {
		t.Error(got)
	}
	sleeping := &App{Services: []Service{{Name: "web", Domains: []string{"a.example.com"}, SleepAfter: "30m"}}}
	if got := IdleSuggestions(sleeping); !slices.Equal(got, []string{"pause", "delete"}) {
		t.Error(got)
	}
	path := &App{Services: []Service{{Name: "web", Domains: []string{"a.example.com"}, Path: "/api"}}}
	if got := IdleSuggestions(path); !slices.Equal(got, []string{"pause", "delete"}) {
		t.Error(got)
	}
	worker := &App{Services: []Service{{Name: "w"}}, Paused: &Pause{}}
	if got := IdleSuggestions(worker); !slices.Equal(got, []string{"delete"}) {
		t.Error(got)
	}
}

func TestIdleWindow(t *testing.T) {
	n := func(i int) *int { return &i }
	for _, c := range []struct {
		p      *Project
		days   int
		notify bool
	}{{nil, 14, true}, {&Project{}, 14, true}, {&Project{IdleDays: n(30)}, 30, true}, {&Project{IdleDays: n(0)}, 14, false}} {
		if d, on := c.p.IdleWindow(); d != c.days || on != c.notify {
			t.Errorf("%+v: %d %v", c.p, d, on)
		}
	}
	if validIdleDays(n(91)) == nil || validIdleDays(n(-1)) == nil || validIdleDays(n(0)) != nil || validIdleDays(nil) != nil {
		t.Error("validIdleDays")
	}
}
