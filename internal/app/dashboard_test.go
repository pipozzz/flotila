package app

import (
	"strings"
	"testing"
)

func TestDashboardValidate(t *testing.T) {
	ok := func() Dashboard {
		return Dashboard{ID: "ops", Title: "Ops", Panels: []Panel{
			{ID: "a1", Kind: PanelAppMetric, Environment: "production", App: "web", Chart: "cpu", W: 6, H: 4},
			{ID: "a2", Kind: PanelDBMetric, Environment: "production", Database: "db", Chart: "memory", X: 6, W: 6, H: 4},
			{ID: "a3", Kind: PanelCustomMetric, Environment: "production", App: "web", Chart: "3f9a01c2", Y: 4, W: 4, H: 4},
			{ID: "a4", Kind: PanelNodeMetric, Chart: "node_disk", X: 4, Y: 4, W: 4, H: 4},
			{ID: "a5", Kind: PanelCheck, Check: "storefront", X: 8, Y: 4, W: 4, H: 3},
			{ID: "a6", Kind: PanelSLO, Environment: "production", App: "web", Service: "web", Y: 8, W: 6, H: 4},
			{ID: "a7", Kind: PanelLogCount, Log: &PanelLog{Level: "error", Q: "timeout"}, Environment: "production", X: 6, Y: 8, W: 6, H: 3},
			{ID: "a8", Kind: PanelLogCount, Search: "a1b2c3d4e5f6", Y: 12, W: 4, H: 3},
			{ID: "a9", Kind: PanelUsage, Environment: "production", X: 4, Y: 12, W: 8, H: 5},
		}}
	}
	d := ok()
	d.Normalize()
	if err := d.Validate(); err != nil {
		t.Fatalf("valid dashboard refused: %v", err)
	}
	if d.Range != "1h" {
		t.Errorf("range default: %q", d.Range)
	}
	many := make([]Panel, DashboardPanels+1)
	for i := range many {
		many[i] = Panel{ID: "p" + strings.Repeat("x", i%10) + string(rune('a'+i%26)), Kind: PanelUsage, W: 2, H: 2}
	}
	for _, c := range []struct {
		name string
		edit func(*Dashboard)
		want string
	}{
		{"bad id", func(d *Dashboard) { d.ID = "Ops!" }, "id:"},
		{"no title", func(d *Dashboard) { d.Title = " " }, "title"},
		{"long title", func(d *Dashboard) { d.Title = strings.Repeat("x", 81) }, "title"},
		{"bad range", func(d *Dashboard) { d.Range = "2d" }, "range"},
		{"too many panels", func(d *Dashboard) { d.Panels = many }, "at most"},
		{"duplicate panel", func(d *Dashboard) { d.Panels[1].ID = "a1" }, "twice"},
		{"unknown kind", func(d *Dashboard) { d.Panels[0].Kind = "promql" }, "kind"},
		{"unknown chart", func(d *Dashboard) { d.Panels[0].Chart = "rate(x[5m])" }, "chart"},
		{"custom chart not an ID", func(d *Dashboard) { d.Panels[2].Chart = "up{}" }, "chart"},
		{"db chart of an app", func(d *Dashboard) { d.Panels[1].Chart = "requests" }, "chart"},
		{"too wide", func(d *Dashboard) { d.Panels[0].X = 8 }, "place"},
		{"too narrow", func(d *Dashboard) { d.Panels[0].W = 1 }, "place"},
		{"too tall", func(d *Dashboard) { d.Panels[0].H = 13 }, "place"},
		{"negative", func(d *Dashboard) { d.Panels[0].Y = -1 }, "place"},
		{"app without env", func(d *Dashboard) { d.Panels[0].Environment = "" }, "environment: required"},
		{"field of another kind", func(d *Dashboard) { d.Panels[3].App = "web" }, "app: not for"},
		{"node panel with env", func(d *Dashboard) { d.Panels[3].Environment = "production" }, "environment: not for"},
		{"bad app name", func(d *Dashboard) { d.Panels[0].App = "a--b" }, "app name"},
		{"bad env name", func(d *Dashboard) { d.Panels[0].Environment = "../x" }, "environment name"},
		{"bad check", func(d *Dashboard) { d.Panels[4].Check = "shop--storefront/x" }, "check"},
		{"slo without service", func(d *Dashboard) { d.Panels[5].Service = "" }, "service: required"},
		{"search with filters", func(d *Dashboard) { d.Panels[7].Environment = "production" }, "saved search"},
		{"bad search", func(d *Dashboard) { d.Panels[7].Search = "zz" }, "search"},
		{"bad level", func(d *Dashboard) { d.Panels[6].Log.Level = "debug" }, "level"},
		{"long q", func(d *Dashboard) { d.Panels[6].Log.Q = strings.Repeat("x", 201) }, "200"},
		{"service without app", func(d *Dashboard) { d.Panels[6].Service = "web" }, "service: needs"},
		{"usage of an app", func(d *Dashboard) { d.Panels[8].App = "web" }, "app: not for"},
		{"control characters", func(d *Dashboard) { d.Description = "a\x00b" }, "control"},
	} {
		d := ok()
		c.edit(&d)
		d.Normalize()
		err := d.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
}

func TestDashboardNormalize(t *testing.T) {
	d := Dashboard{ID: "x", Title: " T ", Panels: []Panel{{ID: "a", Kind: PanelUsage, Log: &PanelLog{}}}}
	d.Normalize()
	if d.Title != "T" || d.Range != "1h" || d.Panels[0].W != 6 || d.Panels[0].H != 4 || d.Panels[0].Log != nil {
		t.Errorf("%+v", d)
	}
	var e Dashboard
	e.Normalize()
	if e.Panels == nil {
		t.Error("panels nil")
	}
}
