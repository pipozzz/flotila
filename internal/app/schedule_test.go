package app

import (
	"testing"
	"time"
)

func n(i int) *int { return &i }

func TestScheduledAt(t *testing.T) {
	sv := Service{Name: "worker", Count: 2, ScheduleTZ: "Europe/Bratislava", Schedule: []ScaleEntry{
		{Cron: "0 20 * * 1-5", Count: n(0)},
		{Cron: "0 7 * * 1-5", Count: n(3)},
	}}
	loc, _ := time.LoadLocation("Europe/Bratislava")
	at := func(s string) time.Time { tm, _ := time.ParseInLocation("2006-01-02 15:04", s, loc); return tm }
	for _, c := range []struct {
		now        string
		count      int
		since, nxt string
	}{
		{"2026-12-16 12:00", 3, "2026-12-16 07:00", "2026-12-16 20:00"}, // Wednesday
		{"2026-12-16 21:00", 0, "2026-12-16 20:00", "2026-12-17 07:00"},
		{"2026-12-19 12:00", 0, "2026-12-18 20:00", "2026-12-21 07:00"}, // Saturday: Friday night's entry
		{"2026-12-21 07:00", 3, "2026-12-21 07:00", "2026-12-21 20:00"}, // exactly at the time
		{"2027-06-01 00:30", 0, "2027-05-31 20:00", "2027-06-01 07:00"}, // summer time
		{"2027-03-29 07:30", 3, "2027-03-29 07:00", "2027-03-29 20:00"}, // the Monday after the switch
	} {
		cur, next := sv.ScheduledAt(at(c.now))
		if cur == nil || cur.Count != c.count || !cur.Since.Equal(at(c.since)) || next == nil || !next.Since.Equal(at(c.nxt)) {
			t.Errorf("%s: %+v next %+v", c.now, cur, next)
		}
	}
	a := &App{Services: []Service{sv, {Name: "web", Count: 1}}}
	if !a.ApplySchedule(at("2026-12-16 12:00")) || a.Scheduled["worker"].Count != 3 || len(a.Scheduled) != 1 {
		t.Fatalf("apply: %+v", a.Scheduled)
	}
	if a.ApplySchedule(at("2026-12-16 13:00")) {
		t.Fatal("no change expected")
	}
	if !a.ApplySchedule(at("2026-12-16 20:01")) || !a.Scheduled["worker"].Off() {
		t.Fatalf("evening: %+v", a.Scheduled)
	}
	a.Services[0].Schedule = nil
	if !a.ApplySchedule(at("2026-12-16 20:02")) || a.Scheduled != nil {
		t.Fatalf("removed: %+v", a.Scheduled)
	}
}

func TestValidateSchedule(t *testing.T) {
	ok := Service{Name: "w", Schedule: []ScaleEntry{{Cron: "0 20 * * 1-5", Count: n(0)}}}
	if errs := ok.validateSchedule(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	as := &Autoscale{Min: 1, Max: 5, CPU: 70}
	for name, sv := range map[string]Service{
		"no count":     {Schedule: []ScaleEntry{{Cron: "0 20 * * *"}}},
		"bad cron":     {Schedule: []ScaleEntry{{Cron: "@daily", Count: n(1)}}},
		"six fields":   {Schedule: []ScaleEntry{{Cron: "0 0 20 * * *", Count: n(1)}}},
		"twice":        {Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(1)}, {Cron: "0 20 * * *", Count: n(2)}}},
		"tz":           {ScheduleTZ: "Mars/Olympus", Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(1)}}},
		"tz alone":     {ScheduleTZ: "UTC"},
		"min no auto":  {Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(1), Min: 1, Max: 2}}},
		"auto count":   {Autoscale: as, Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(2)}}},
		"auto min>max": {Autoscale: as, Schedule: []ScaleEntry{{Cron: "0 20 * * *", Min: 3, Max: 2}}},
		"volumes":      {Volumes: []Volume{{Name: "d", Path: "/d"}}, Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(1)}}},
	} {
		if errs := sv.validateSchedule(""); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	auto := Service{Autoscale: as, Schedule: []ScaleEntry{{Cron: "0 20 * * *", Count: n(0)}, {Cron: "0 7 * * *", Min: 2, Max: 8}}}
	if errs := auto.validateSchedule(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	cur, _ := auto.ScheduledAt(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	if cur.Min != 2 || cur.Max != 8 || cur.Count != 2 || cur.Off() {
		t.Fatalf("autoscale entry: %+v", cur)
	}
}
