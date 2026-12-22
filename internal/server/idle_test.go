package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestIdleState(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cost := &app.Cost{Total: 12.5}
	rep := &idleReport{Days: 14, Currency: "EUR", Apps: []idleApp{
		{ID: "p--prod--old", Status: app.IdleYes, Reasons: []string{"no requests in 14 days"}, Suggestions: []string{"pause", "delete"}, Cost: cost},
		{ID: "p--prod--new", Status: app.IdleYes, Reasons: []string{"never deployed"}},
		{ID: "p--prod--busy", Status: app.IdleActive},
		{ID: "p--prod--dunno", Status: app.IdleUnknown},
	}}
	old := &store.IdleState{Apps: map[string]*store.IdleMark{
		"p--prod--old":  {Since: now.Add(-20 * 24 * time.Hour), Notified: now.Add(-15 * 24 * time.Hour)},
		"p--prod--busy": {Since: now.Add(-3 * 24 * time.Hour), Notified: now.Add(-3 * 24 * time.Hour)},
	}}
	st := idleState(old, rep, true, now)
	if len(st.Apps) != 2 || st.Apps["p--prod--busy"] != nil || st.Apps["p--prod--dunno"] != nil {
		t.Fatalf("apps %+v", st.Apps)
	}
	o := st.Apps["p--prod--old"]
	// A window passed since the last app_idle: notified again; since kept.
	if !o.Since.Equal(now.Add(-20*24*time.Hour)) || !o.Notified.Equal(now) || o.Cost == nil || *o.Cost != 12.5 {
		t.Errorf("old %+v", o)
	}
	if n := st.Apps["p--prod--new"]; !n.Since.Equal(now) || !n.Notified.Equal(now) || n.Cost != nil {
		t.Errorf("new %+v", n)
	}
	// Within the window: not again.
	st2 := idleState(st, rep, true, now.Add(time.Hour))
	if !st2.Apps["p--prod--old"].Notified.Equal(now) {
		t.Errorf("notified again within the window: %+v", st2.Apps["p--prod--old"])
	}
	// idle_days 0: marked, never notified.
	if st3 := idleState(&store.IdleState{}, rep, false, now); !st3.Apps["p--prod--new"].Notified.IsZero() {
		t.Error("notified with notify off")
	}
	d := idleDetail(st, o)
	if d != "unused for 14 days: no requests in 14 days; about 12.50 EUR a month; consider pausing it, deleting it" {
		t.Error(d)
	}
}

func TestIdleQueries(t *testing.T) {
	p95, hours, cover := idleCPUQueries("shop", 14*24*time.Hour)
	if !strings.Contains(p95, `job=~"^shop--.+"`) || !strings.HasPrefix(p95, "quantile_over_time(0.95, (sum by (job) (nomad_client_allocs_cpu_total_ticks{") ||
		!strings.Contains(p95, "[1209600s:5m]") || !strings.HasSuffix(hours, "/ 12") || !strings.Contains(cover, "timestamp(up)") {
		t.Errorf("%s\n%s\n%s", p95, hours, cover)
	}
	if got := idleTrafficStats(); !strings.Contains(got, `count() if ("request.headers.User-Agent":~"(?i)bot|`) || !strings.Contains(got, `or "request.headers.User-Agent":"") b`) {
		t.Error(got)
	}
}

func TestHostAppOf(t *testing.T) {
	a := &app.App{ID: "p--prod--a", Services: []app.Service{{Name: "web", Port: 80, Domains: []string{"A.example.com", "*.wild.example.com"}}}}
	b := &app.App{ID: "p--prod--b", Services: []app.Service{{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Path: "/api"}}}
	hostApp, domains := trafficHostApps([]*app.App{b, a})
	if len(domains) != 3 {
		t.Error(domains)
	}
	for host, want := range map[string]string{"a.example.com:443": "p--prod--a", "x.wild.example.com": "p--prod--a", "other.example.com": ""} {
		if got := hostAppOf(hostApp, host); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
}

func TestDigestIdleLine(t *testing.T) {
	c1, c2 := 10.0, 2.5
	r := &digestReport{Project: "p", Period: "week", IdleCurrency: "EUR", IdleApps: []digestIdle{
		{App: "p/prod/a", Reasons: []string{"no requests in 14 days", "last deployed 30 days ago"}, Cost: &c1},
		{App: "p/prod/b", Reasons: []string{"never deployed"}, Cost: &c2},
	}}
	text := r.text()
	if !strings.Contains(text, "Idle apps: 2 unused, about 12.50 EUR a month: p/prod/a (no requests in 14 days; last deployed 30 days ago), p/prod/b (never deployed)") {
		t.Error(text)
	}
}
