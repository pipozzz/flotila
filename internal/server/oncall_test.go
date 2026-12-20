package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestOnCallAt(t *testing.T) {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC) // a Monday
	sc := &store.Schedule{
		TimeZone: "Europe/Bratislava", // UTC+1 in December
		Layers: []store.Layer{
			{Users: []string{"ana", "ben", "cyril"}, Start: start, RotationDays: 7},
			// Nights on weekdays: 22:00-06:00 local, belonging to the day they start.
			{Name: "nights", Users: []string{"dora"}, Start: start, RotationDays: 1, Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "22:00", To: "06:00"},
		},
		Overrides: []store.Override{{User: "eva", From: start.Add(48 * time.Hour), Until: start.Add(50 * time.Hour)}},
	}
	for _, c := range []struct {
		at        time.Time
		user, src string
	}{
		{start.Add(-time.Hour), "", ""},
		{start, "ana", "layer 1"},
		{start.Add(7 * 24 * time.Hour), "ben", "layer 1"},
		{start.Add(21*24*time.Hour + time.Hour), "ana", "layer 1"},          // wrapped around
		{time.Date(2026, 12, 7, 21, 30, 0, 0, time.UTC), "dora", "nights"},  // Mon 22:30 local
		{time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC), "dora", "nights"},    // Tue 05:00 local, Monday's night
		{time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC), "ana", "layer 1"},    // Tue 06:00 local
		{time.Date(2026, 12, 12, 21, 30, 0, 0, time.UTC), "ana", "layer 1"}, // Sat night: no night layer
		{time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC), "ana", "layer 1"},   // Sun 03:00: Saturday's night, none
		{time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC), "dora", "nights"},   // Sat 03:00: Friday's night
		{start.Add(49 * time.Hour), "eva", "override"},
	} {
		if u, src := onCallAt(sc, c.at); u != c.user || src != c.src {
			t.Errorf("%s: %s (%s), want %s (%s)", c.at, u, src, c.user, c.src)
		}
	}
	sh := shifts(sc, start, start.Add(24*time.Hour))
	var got []string
	for _, s := range sh {
		got = append(got, s.User+"@"+s.Start.Format("15:04"))
	}
	if strings.Join(got, " ") != "ana@09:00 dora@21:00 ana@05:00" {
		t.Fatalf("shifts: %v", got)
	}
	if !sh[len(sh)-1].End.Equal(start.Add(24 * time.Hour)) {
		t.Fatalf("last shift ends %s", sh[len(sh)-1].End)
	}
}

func TestValidSchedule(t *testing.T) {
	users := func(u string) bool { return u == "ana" || u == "ben" }
	now := time.Now().UTC()
	ok := func() *store.Schedule {
		return &store.Schedule{Layers: []store.Layer{{Users: []string{"ana", "ben"}, Start: now}}}
	}
	sc := ok()
	sc.Overrides = []store.Override{{User: "ben", From: now.Add(-90 * 24 * time.Hour), Until: now.Add(-60 * 24 * time.Hour)}}
	if err := validSchedule(sc, users, now); err != nil || sc.Layers[0].RotationDays != 7 || len(sc.Overrides) != 0 {
		t.Fatalf("defaults: %v %+v", err, sc)
	}
	for name, mut := range map[string]func(*store.Schedule){
		"no layers":    func(s *store.Schedule) { s.Layers = nil },
		"unknown user": func(s *store.Schedule) { s.Layers[0].Users = []string{"zed"} },
		"no start":     func(s *store.Schedule) { s.Layers[0].Start = time.Time{} },
		"bad day":      func(s *store.Schedule) { s.Layers[0].Days = []string{"monday"} },
		"from only":    func(s *store.Schedule) { s.Layers[0].From = "09:00" },
		"bad hour":     func(s *store.Schedule) { s.Layers[0].From, s.Layers[0].To = "25:00", "09:00" },
		"bad zone":     func(s *store.Schedule) { s.TimeZone = "Mars/Olympus" },
		"rotation":     func(s *store.Schedule) { s.Layers[0].RotationDays = 400 },
		"override":     func(s *store.Schedule) { s.Overrides = []store.Override{{User: "ana", From: now, Until: now}} },
	} {
		sc := ok()
		mut(sc)
		if err := validSchedule(sc, users, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEventAckText(t *testing.T) {
	e := event{Event: "check_down", Name: "shop--api", Detail: "down", AckURL: "https://flotila.example.com/ack/x"}
	if !strings.HasSuffix(e.text(), "\nAcknowledge: https://flotila.example.com/ack/x") {
		t.Fatal(e.text())
	}
}
