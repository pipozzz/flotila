package app

import (
	"strings"
	"testing"
	"time"
)

func TestFreezeWindows(t *testing.T) {
	p := &Project{Name: "shop", Environments: []string{"production", "staging"}, Freezes: []Freeze{
		{Environments: []string{"production"}, Cron: "0 16 * * 5", Duration: "64h", TimeZone: "Europe/Bratislava", Reason: "weekend"},
		{From: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), Until: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC), Reason: "holidays"},
	}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	bratislava, _ := time.LoadLocation("Europe/Bratislava")
	sat := time.Date(2026, 12, 19, 12, 0, 0, 0, bratislava) // a Saturday
	f := p.FrozenAt("production", sat)
	if f == nil || f.Reason != "weekend" || !f.Until.Equal(time.Date(2026, 12, 21, 8, 0, 0, 0, bratislava)) {
		t.Fatalf("saturday: %+v", f)
	}
	if p.FrozenAt("staging", sat) != nil {
		t.Fatal("staging is not in the weekend window")
	}
	if f := p.FrozenAt("production", time.Date(2026, 12, 21, 8, 0, 0, 0, bratislava)); f != nil {
		t.Fatalf("monday 8:00 still frozen: %+v", f)
	}
	thu := time.Date(2026, 12, 17, 12, 0, 0, 0, bratislava)
	if n := p.NextFreeze("production", thu); n == nil || !n.Start.Equal(time.Date(2026, 12, 18, 16, 0, 0, 0, bratislava)) {
		t.Fatalf("next: %+v", n)
	}
	// The holidays cover both; on the Friday of the weekend window the longer one wins.
	fri := time.Date(2026, 12, 25, 18, 0, 0, 0, bratislava)
	if f := p.FrozenAt("production", fri); f == nil || f.Reason != "holidays" {
		t.Fatalf("holidays: %+v", f)
	}
	if f := p.FrozenAt("staging", fri); f == nil || f.Reason != "holidays" {
		t.Fatalf("holidays staging: %+v", f)
	}
	p.DropFreezeEnv("production")
	if len(p.Freezes) != 1 || p.Freezes[0].Reason != "holidays" {
		t.Fatalf("drop: %+v", p.Freezes)
	}
}

func TestFreezeValidate(t *testing.T) {
	for _, f := range []Freeze{
		{Cron: "0 16 * * 5"},
		{Cron: "0 16 * * 5", Duration: "1000h"},
		{Cron: "nope", Duration: "1h"},
		{Cron: "0 16 * * 5", Duration: "1h", From: time.Now(), Until: time.Now().Add(time.Hour)},
		{From: time.Now(), Until: time.Now().Add(-time.Hour)},
		{Cron: "0 16 * * 5", Duration: "1h", TimeZone: "Mars/Olympus"},
		{Environments: []string{"qa"}, Cron: "0 16 * * 5", Duration: "1h"},
	} {
		p := &Project{Name: "shop", Environments: []string{"production"}, Freezes: []Freeze{f}}
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "freezes[0]") {
			t.Errorf("%+v: %v", f, err)
		}
	}
}
