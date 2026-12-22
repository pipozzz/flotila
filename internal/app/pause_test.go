package app

import (
	"testing"
	"time"
)

func TestKeepPause(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	old := &App{Services: []Service{{Name: "web"}, {Name: "worker"}},
		Paused: &Pause{At: now, By: "ann"}, PausedCounts: map[string]int{"web": 2, "worker": 1}}
	a := &App{Services: []Service{{Name: "web"}}, Paused: nil, PausedCounts: map[string]int{"web": 9}, ResumeCounts: map[string]int{"web": 1}}
	a.KeepPause(old)
	if !a.IsPaused() || a.Paused.By != "ann" || len(a.PausedCounts) != 1 || a.PausedCounts["web"] != 2 || a.ResumeCounts != nil {
		t.Fatalf("%+v %v %v", a.Paused, a.PausedCounts, a.ResumeCounts)
	}
	// The cron entries the pause suspended stay suspended after a save.
	c := &App{Cron: []Cron{{Name: "tick"}, {Name: "other"}}}
	c.KeepPause(&App{Paused: &Pause{At: now, Cron: []string{"tick"}}})
	if !c.Cron[0].Suspended || c.Cron[1].Suspended {
		t.Fatalf("cron after a save: %+v", c.Cron)
	}
	// A PUT cannot pause an app.
	b := &App{Services: []Service{{Name: "web"}}, Paused: &Pause{At: now}}
	b.KeepPause(&App{})
	if b.IsPaused() || b.PausedCounts != nil {
		t.Fatal("paused by a PUT")
	}
	b.KeepPause(nil)
	if b.IsPaused() {
		t.Fatal("paused without a record")
	}
}

func TestPauseCron(t *testing.T) {
	a := &App{Cron: []Cron{{Name: "a"}, {Name: "b", Suspended: true}, {Name: "c"}}}
	got := a.SuspendCronForPause()
	if len(got) != 2 || got[0] != "a" || got[1] != "c" || !a.Cron[0].Suspended || !a.Cron[2].Suspended {
		t.Fatalf("%v %+v", got, a.Cron)
	}
	// A cron removed while paused is skipped; b stays suspended.
	a.Cron = a.Cron[:2]
	if !a.ResumeCron(got) || a.Cron[0].Suspended || !a.Cron[1].Suspended {
		t.Fatalf("%+v", a.Cron)
	}
	if a.ResumeCron(got) {
		t.Fatal("changed twice")
	}
}

func TestAppUsagePaused(t *testing.T) {
	a := &App{Services: []Service{{Name: "web", Count: 2, CPU: 100, MemoryMB: 128, Volumes: []Volume{{Name: "data", Path: "/data"}}}}}
	if u := AppUsage(a); u.CPU != 200 || u.MemoryMB != 256 || u.Volumes != 1 {
		t.Fatalf("%+v", u)
	}
	a.Paused = &Pause{At: time.Now()}
	if u := AppUsage(a); u.CPU != 0 || u.MemoryMB != 0 || u.Volumes != 1 || u.Apps != 1 {
		t.Fatalf("paused: %+v", u)
	}
}
