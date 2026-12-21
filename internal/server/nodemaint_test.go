package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestNodeMaintAction(t *testing.T) {
	now := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	win := func(status string, f func(*store.NodeMaint)) *store.NodeMaint {
		m := &store.NodeMaint{ID: "nm-1", Status: status, Start: now.Add(-time.Minute), End: now.Add(time.Hour), Applied: true, Created: now.Add(-time.Hour)}
		if f != nil {
			f(m)
		}
		return m
	}
	cases := []struct {
		name string
		m    *store.NodeMaint
		want string
	}{
		{"scheduled, later", win("scheduled", func(m *store.NodeMaint) { m.Start = now.Add(time.Minute) }), ""},
		{"scheduled, due", win("scheduled", nil), "start"},
		{"scheduled, over", win("scheduled", func(m *store.NodeMaint) { m.End = now }), "expire"},
		{"active", win("active", nil), ""},
		{"active, over", win("active", func(m *store.NodeMaint) { m.End = now.Add(-time.Second) }), "end"},
		{"active, drain failed, retry later", win("active", func(m *store.NodeMaint) { m.Applied, m.LeaseUntil = false, now.Add(time.Second) }), ""},
		{"active, drain failed, retry", win("active", func(m *store.NodeMaint) { m.Applied, m.LeaseUntil = false, now.Add(-time.Second) }), "apply"},
		{"active, another replica applies", win("active", func(m *store.NodeMaint) { m.Applied, m.Owner, m.LeaseUntil = false, "other", now.Add(time.Minute) }), ""},
		{"ended, applied", win("ended", func(m *store.NodeMaint) { m.Ended = now.Add(-time.Hour) }), ""},
		{"ended, not applied", win("ended", func(m *store.NodeMaint) { m.Applied, m.Ended = false, now }), "apply"},
		{"ended long ago", win("ended", func(m *store.NodeMaint) { m.Ended = now.Add(-31 * 24 * time.Hour) }), "purge"},
		{"cancelled long ago", win("cancelled", func(m *store.NodeMaint) { m.Ended = now.Add(-31 * 24 * time.Hour) }), "purge"},
		{"failed recently", win("failed", func(m *store.NodeMaint) { m.Ended = now.Add(-time.Hour) }), ""},
	}
	for _, c := range cases {
		if got := nodeMaintAction(c.m, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNodeMaintEventType(t *testing.T) {
	found := false
	for _, e := range eventTypes {
		found = found || e == "node_maintenance"
	}
	if !found {
		t.Fatal("node_maintenance is not an event type")
	}
}
