package app

import (
	"strings"
	"testing"
	"time"
)

func TestShutdownValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		s    *Shutdown
		want string
	}{
		{"none", nil, ""},
		{"ok", &Shutdown{Timeout: "30s", Signal: " quit ", Delay: "5s"}, ""},
		{"long", &Shutdown{Timeout: "30m", Signal: "SIGWINCH", Delay: "5m"}, ""},
		{"zero delay", &Shutdown{Delay: "0s"}, ""},
		{"timeout small", &Shutdown{Timeout: "500ms"}, "timeout"},
		{"timeout big", &Shutdown{Timeout: "31m"}, "timeout"},
		{"timeout text", &Shutdown{Timeout: "soon"}, "timeout"},
		{"delay big", &Shutdown{Delay: "6m"}, "delay"},
		{"delay negative", &Shutdown{Delay: "-1s"}, "delay"},
		{"signal", &Shutdown{Signal: "SIGKILL"}, "signal: one of SIGTERM"},
	} {
		a := App{ID: MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "x",
			Services: []Service{{Name: "web", Count: 1, Shutdown: c.s}}}
		a.Defaults()
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestShutdownNormalize(t *testing.T) {
	sv := Service{Shutdown: &Shutdown{Signal: " term ", Timeout: " 1m "}}
	sv.normalizeShutdown()
	if s := sv.Shutdown; s.Signal != "SIGTERM" || s.Timeout != "1m" || s.TimeoutDuration() != time.Minute || s.DelayDuration() != 0 {
		t.Fatalf("normalized %+v", s)
	}
	empty := Service{Shutdown: &Shutdown{Signal: " "}}
	if empty.normalizeShutdown(); empty.Shutdown != nil {
		t.Fatal("an empty shutdown kept")
	}
	if (*Shutdown)(nil).TimeoutDuration() != 0 || (*Shutdown)(nil).DelayDuration() != 0 {
		t.Fatal("nil durations")
	}
}
