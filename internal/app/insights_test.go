package app

import "testing"

func TestInsightsOn(t *testing.T) {
	on, off := true, false
	for _, c := range []struct {
		kind     string
		insights *bool
		want     bool
	}{
		{"postgres", nil, false}, {"postgres", &on, true}, {"mysql", nil, true}, {"mysql", &off, false},
		{"mariadb", nil, false}, {"mariadb", &on, true}, {"redis", &on, false},
	} {
		d := Database{Kind: c.kind, Insights: c.insights}
		if d.InsightsOn() != c.want {
			t.Errorf("%s %v: %v", c.kind, c.insights, !c.want)
		}
	}
	d := Database{ID: "p--e--db", Project: "p", Environment: "e", Name: "db", Kind: "redis", Insights: &on}
	d.Defaults()
	if d.Validate() == nil {
		t.Error("redis with insights passed")
	}
	d.Kind, d.Version = "mariadb", ""
	d.Defaults()
	if err := d.Validate(); err != nil {
		t.Error(err)
	}
}
