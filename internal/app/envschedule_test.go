package app

import (
	"strings"
	"testing"
	"time"
)

func TestEnvScheduleAt(t *testing.T) {
	s := &EnvSchedule{TimeZone: "Europe/Bratislava", Pause: []string{"0 20 * * 1-5"}, Resume: []string{"0 7 * * 1-5"}}
	loc, _ := time.LoadLocation("Europe/Bratislava")
	at := func(v string) time.Time { tm, _ := time.ParseInLocation("2006-01-02 15:04", v, loc); return tm }
	for _, c := range []struct {
		now, action, since, nextAction, next string
	}{
		{"2026-12-16 12:00", EnvResume, "2026-12-16 07:00", EnvPause, "2026-12-16 20:00"}, // Wednesday
		{"2026-12-16 21:00", EnvPause, "2026-12-16 20:00", EnvResume, "2026-12-17 07:00"},
		{"2026-12-19 12:00", EnvPause, "2026-12-18 20:00", EnvResume, "2026-12-21 07:00"}, // Saturday
		{"2026-12-21 07:00", EnvResume, "2026-12-21 07:00", EnvPause, "2026-12-21 20:00"},
		{"2027-06-01 00:30", EnvPause, "2027-05-31 20:00", EnvResume, "2027-06-01 07:00"}, // summer time
	} {
		cur, next := s.At(at(c.now))
		if cur == nil || cur.Action != c.action || !cur.Since.Equal(at(c.since)) || next == nil || next.Action != c.nextAction || !next.Since.Equal(at(c.next)) {
			t.Errorf("%s: %+v next %+v", c.now, cur, next)
		}
	}
	// The same minute: the pause wins.
	s = &EnvSchedule{Pause: []string{"0 20 * * *"}, Resume: []string{"0 20 * * *"}}
	if cur, next := s.At(time.Date(2026, 12, 16, 21, 0, 0, 0, time.UTC)); cur.Action != EnvPause || next.Action != EnvPause {
		t.Fatalf("%+v %+v", cur, next)
	}
	var none *EnvSchedule
	if cur, next := none.At(time.Now()); cur != nil || next != nil {
		t.Fatal("nil schedule")
	}
}

func TestEnvScheduleValidate(t *testing.T) {
	ok := EnvSchedule{Pause: []string{"0 20 * * 1-5"}, Resume: []string{"0 7 * * 1-5"}, TimeZone: "Europe/Bratislava", Exclude: []string{"db-admin", "c"}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		s    EnvSchedule
		want string
	}{
		{EnvSchedule{Pause: []string{"0 20 * * *"}}, "at least one pause and one resume"},
		{EnvSchedule{Pause: []string{"0 20 * *"}, Resume: []string{"0 7 * * *"}}, "five fields"},
		{EnvSchedule{Pause: []string{"0 7 * * *"}, Resume: []string{"0 7 * * *"}}, "twice"},
		{EnvSchedule{Pause: []string{"0 20 * * *"}, Resume: []string{"0 7 * * *"}, TimeZone: "Mars/Olympus"}, "unknown time_zone"},
		{EnvSchedule{Pause: []string{"0 20 * * *"}, Resume: []string{"0 7 * * *"}, Exclude: []string{"Bad_Name"}}, "not an app name"},
	} {
		if err := c.s.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.s, err)
		}
	}
}

func TestPausedBySchedule(t *testing.T) {
	a := &App{}
	if a.PausedBySchedule() {
		t.Fatal("not paused")
	}
	a.Paused = &Pause{At: time.Now()}
	if a.PausedBySchedule() {
		t.Fatal("by hand")
	}
	a.Paused.Origin = PauseOriginSchedule
	if !a.PausedBySchedule() {
		t.Fatal("by schedule")
	}
	// A save keeps the origin.
	b := &App{}
	b.KeepPause(a)
	if !b.PausedBySchedule() {
		t.Fatal("kept")
	}
}
