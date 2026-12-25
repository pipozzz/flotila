package server

import (
	"testing"
	"time"
)

func TestSessionPolicy(t *testing.T) {
	for _, bad := range []sessionPolicy{{IdleMinutes: 5}, {IdleMinutes: 721}, {MaxHours: 13}, {MaxHours: -1}} {
		if bad.validate() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	for _, ok := range []sessionPolicy{{}, {IdleMinutes: 15}, {IdleMinutes: 720, MaxHours: 12}, {MaxHours: 1}} {
		if err := ok.validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	p := sessionPolicy{IdleMinutes: 30, MaxHours: 8}
	if why := p.refuses(now.Add(-time.Hour), now.Add(-10*time.Minute), now); why != "" {
		t.Errorf("active session refused: %s", why)
	}
	if p.refuses(now.Add(-time.Hour), now.Add(-31*time.Minute), now) == "" {
		t.Error("idle session kept")
	}
	if p.refuses(now.Add(-9*time.Hour), now.Add(-time.Minute), now) == "" {
		t.Error("old session kept")
	}
	if (sessionPolicy{}).refuses(now.Add(-11*time.Hour), now.Add(-5*time.Hour), now) != "" {
		t.Error("no policy refused")
	}
	created, seen, exp := now.Add(-time.Hour), now.Add(-5*time.Minute), now.Add(11*time.Hour)
	if got := p.ends(created, seen, exp); !got.Equal(seen.Add(30 * time.Minute)) {
		t.Errorf("ends %v", got)
	}
	if got := (sessionPolicy{MaxHours: 2}).ends(created, seen, exp); !got.Equal(created.Add(2 * time.Hour)) {
		t.Errorf("ends %v", got)
	}
	if got := (sessionPolicy{}).ends(created, seen, exp); !got.Equal(exp) {
		t.Errorf("ends %v", got)
	}
	if got := readSessionPolicy(map[string]string{"idle_minutes": "3"}); got != (sessionPolicy{ReauthMinutes: defaultReauthMinutes}) {
		t.Errorf("an invalid stored policy read as %+v", got)
	}
}
