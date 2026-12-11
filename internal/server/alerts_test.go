package server

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestEvalAlerts(t *testing.T) {
	st := &store.NotifyState{}
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	down := condition{Key: "service_down/shop--prod--web/web", Event: "service_down", Name: "shop--prod--web", Project: "shop",
		Detail: "service web: 1 of 3 instances running", For: 3 * time.Minute}
	crash := condition{Key: "crash_loop/abc/app", Event: "crash_loop", Name: "shop--prod--web", Detail: "restarted"}
	disk := condition{Key: "disk_high/n1/sda1", Event: "disk_high", Name: "node n1", Detail: "95% full", For: 5 * time.Minute}

	step := func(at time.Duration, conds []condition, unknown ...string) (bool, []event) {
		return evalAlerts(st, conds, unknown, t0.Add(at), nil)
	}
	// New conditions are pending; one without a delay fires at once.
	if ch, out := step(0, []condition{down, crash, disk}); !ch || len(out) != 1 || out[0].Event != "crash_loop" {
		t.Fatalf("first check: %v %+v", ch, out)
	}
	// Nothing new: no write, nothing sent.
	if ch, out := step(time.Minute, []condition{down, crash, disk}); ch || len(out) != 0 {
		t.Fatalf("unchanged: %v %+v", ch, out)
	}
	// After 3 minutes the service alert fires, once.
	if _, out := step(3*time.Minute, []condition{down, crash, disk}); len(out) != 1 || out[0].Event != "service_down" || out[0].Resolved {
		t.Fatalf("service_down: %+v", out)
	}
	if _, out := step(4*time.Minute, []condition{down, crash, disk}); len(out) != 0 {
		t.Fatalf("fired twice: %+v", out)
	}
	// Prometheus unreachable: disk stays pending (no resolve, no reset);
	// the service recovers and the crash loop ends: both resolve.
	_, out := step(6*time.Minute, nil, "memory_high/", "disk_high/")
	if len(out) != 2 || !out[0].Resolved || !out[1].Resolved {
		t.Fatalf("resolve: %+v", out)
	}
	for _, e := range out {
		if e.Event == "service_down" && !strings.Contains(e.Detail, "(for 6m0s)") {
			t.Errorf("resolved detail %q", e.Detail)
		}
		if !strings.Contains(e.text(), "resolved") || !strings.HasPrefix(e.text(), "✅") {
			t.Errorf("text %q", e.text())
		}
	}
	if _, ok := st.Pending[disk.Key]; !ok {
		t.Fatal("disk pending lost while its source was unknown")
	}
	// Disk is still full once Prometheus answers: it fires (pending since t0).
	if _, out := step(7*time.Minute, []condition{disk}); len(out) != 1 || out[0].Event != "disk_high" || !strings.HasPrefix(out[0].text(), "🚨") {
		t.Fatalf("disk: %+v", out)
	}
	// A condition that clears before its time is forgotten without a message.
	step(8*time.Minute, []condition{disk, down})
	if _, out := step(9*time.Minute, []condition{disk}); len(out) != 0 || st.Pending[down.Key] != (time.Time{}) {
		t.Fatalf("short blip: %+v %v", out, st.Pending)
	}
}

func TestAlertRules(t *testing.T) {
	obs := []observation{
		{kind: "memory_high", target: "shop--prod--web/web", name: "shop--prod--web", project: "shop", env: "prod", ws: "web", value: 95,
			detail: func(th float64) string { return "95% (alert at " + strconv.FormatFloat(th, 'g', -1, 64) + "%)" }},
		{kind: "memory_high", target: "blog--prod--ghost/web", name: "blog--prod--ghost", project: "blog", env: "prod", ws: "ghost", value: 80},
		{kind: "node_down", target: "n1", name: "node n1"},
	}
	rules := builtinRules()
	rules = append(rules,
		&store.AlertRule{Name: "blog-memory", Kind: "memory_high", Threshold: 75, For: 60, Project: "blog", Channels: []string{"blog-team"}},
		&store.AlertRule{Name: "staging-memory", Kind: "memory_high", Threshold: 50, Project: "shop", Environment: "staging"},
		&store.AlertRule{Name: "off", Kind: "node_down", Disabled: true},
	)
	got := map[string]condition{}
	for _, c := range conditions(rules, obs) {
		got[c.Key] = c
	}
	if len(got) != 3 {
		t.Fatalf("conditions %+v", got)
	}
	// The built-in rule keeps the key alerts had before rules.
	if c := got["memory_high/shop--prod--web/web"]; c.Rule != "memory_high" || c.For != 5*time.Minute || c.Detail != "95% (alert at 90%)" {
		t.Fatalf("built-in %+v", c)
	}
	if c := got["memory_high/blog--prod--ghost/web#blog-memory"]; c.For != time.Minute || c.Channels[0] != "blog-team" || c.Project != "blog" {
		t.Fatalf("scoped %+v", c)
	}
	if _, ok := got["node_down/n1"]; !ok {
		t.Fatal("node_down missing")
	}

	// A silenced rule fires and resolves without being sent.
	st := &store.NotifyState{}
	now := time.Now()
	c := got["memory_high/blog--prod--ghost/web#blog-memory"]
	c.For = 0
	muted := func(rule, key string) bool { return rule == "blog-memory" }
	_, out := evalAlerts(st, []condition{c}, nil, now, muted)
	if len(out) != 1 || !out[0].silenced || out[0].alertKey != c.Key || !st.Firing[c.Key].Silenced {
		t.Fatalf("muted fire %+v", out)
	}
	_, out = evalAlerts(st, nil, nil, now.Add(time.Minute), nil)
	if len(out) != 1 || !out[0].Resolved || !out[0].silenced || out[0].channels[0] != "blog-team" {
		t.Fatalf("muted resolve %+v", out)
	}
}
