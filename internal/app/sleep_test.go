package app

import (
	"testing"
	"time"
)

func TestSleepValidate(t *testing.T) {
	base := func(sleep string, domains ...string) *App {
		a := &App{ID: "p--e--web", Name: "web", Project: "p", Environment: "e", Image: "nginx",
			Services: []Service{{Name: "web", Port: 80, Count: 1, Domains: domains, SleepAfter: sleep}}}
		a.Defaults()
		return a
	}
	if err := base("30m", "web.example.com").Validate(); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]*App{
		"too short":  base("1m", "web.example.com"),
		"too long":   base("200h", "web.example.com"),
		"no unit":    base("30", "web.example.com"),
		"no domains": base("30m"),
	} {
		if a.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if d := base("2h", "web.example.com").Services[0].SleepDuration(); d != 2*time.Hour {
		t.Fatalf("duration %s", d)
	}
}

func TestKeepSleep(t *testing.T) {
	now := time.Now()
	old := &App{Services: []Service{{Name: "web", SleepAfter: "30m"}, {Name: "api", SleepAfter: "30m"}},
		Sleeping: map[string]time.Time{"web": now, "api": now}, Woken: map[string]time.Time{"web": now}}
	a := &App{Services: []Service{{Name: "web", SleepAfter: "1h"}, {Name: "api"}},
		Sleeping: map[string]time.Time{"worker": now}} // a PUT cannot set it
	a.KeepSleep(old)
	if !a.Asleep("web") || a.Asleep("api") || a.Asleep("worker") || a.Woken["web"].IsZero() {
		t.Fatalf("sleeping %v woken %v", a.Sleeping, a.Woken)
	}
	a.KeepSleep(nil)
	if a.Sleeping != nil || a.Woken != nil {
		t.Fatal("a new app sleeps")
	}
}
