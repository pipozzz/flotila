package main

import (
	"strings"
	"testing"
	"time"
)

func TestSpanDuration(t *testing.T) {
	for s, want := range map[string]time.Duration{"30m": 30 * time.Minute, "2h": 2 * time.Hour, "7d": 168 * time.Hour, "30d": 720 * time.Hour,
		"": 0, "0d": 0, "31d": 0, "10s": 0, "-1h": 0, "2": 0, "721h": 0} {
		if d, err := spanDuration(s); d != want || (err == nil) != (want > 0) {
			t.Errorf("%q: %v %v", s, d, err)
		}
	}
}

// What is neither a rule nor a firing alert, or is on several, is refused
// before anything is sent (c is nil).
func TestSilenceAlertRefuses(t *testing.T) {
	l := cliAlerts{Firing: []cliAlert{{Key: "memory_high/a", Name: "shop--prod--web"}, {Key: "error_rate/a", Name: "app shop--prod--web"}}}
	for what, want := range map[string]string{"nope": "neither", "shop/prod/web": "error_rate/a"} {
		if err := silenceAlert(nil, l, what, "1h", "", false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestCheckID(t *testing.T) {
	for s, want := range map[string]string{"shop/home": "shop--home", "shop--home": "shop--home", "home": "", "a/b/c": "", "/x": ""} {
		if id, err := checkID(s); id != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", s, id, err)
		}
	}
}
