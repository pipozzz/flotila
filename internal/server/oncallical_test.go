package server

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

func TestICalText(t *testing.T) {
	if got := icalText("a,b;c\\d\r\ne\nf\x01g"); got != `a\,b\;c\\d\ne\nfg` {
		t.Fatalf("escaped: %q", got)
	}
}

func TestICalLineFolding(t *testing.T) {
	var b strings.Builder
	long := "SUMMARY:" + strings.Repeat("ž", 60) + strings.Repeat("x", 100) // 2-byte runes
	icalLine(&b, long)
	out := b.String()
	if !strings.HasSuffix(out, "\r\n") {
		t.Fatal("no CRLF at the end")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n")
	if len(lines) < 3 {
		t.Fatalf("not folded: %q", out)
	}
	var joined strings.Builder
	for i, l := range lines {
		if len(l) > 75 {
			t.Fatalf("line %d has %d octets", i, len(l))
		}
		if !utf8.ValidString(l) {
			t.Fatalf("line %d splits a character: %q", i, l)
		}
		if i > 0 {
			if l[0] != ' ' {
				t.Fatalf("continuation %d without a space: %q", i, l)
			}
			l = l[1:]
		}
		joined.WriteString(l)
	}
	if joined.String() != long {
		t.Fatal("unfolded text differs")
	}
	b.Reset()
	icalLine(&b, "END:VEVENT")
	if b.String() != "END:VEVENT\r\n" {
		t.Fatalf("short line: %q", b.String())
	}
}

func TestCalendarWindow(t *testing.T) {
	a, b := calendarWindow(time.Date(2026, 12, 22, 0, 1, 0, 0, time.UTC))
	c, d := calendarWindow(time.Date(2026, 12, 22, 23, 59, 0, 0, time.FixedZone("x", -3600)).Add(-time.Hour))
	if !a.Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) || !b.Equal(time.Date(2027, 3, 23, 0, 0, 0, 0, time.UTC)) || !a.Equal(c) || !b.Equal(d) {
		t.Fatalf("window %s-%s, %s-%s", a, b, c, d)
	}
}

func TestScheduleCalendar(t *testing.T) {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	sc := &store.Schedule{ID: "shop--primary", Project: "shop", Name: "primary",
		Layers:    []store.Layer{{Name: "weekly, day", Users: []string{"ana", "ben"}, Start: start, RotationDays: 7}},
		Overrides: []store.Override{{User: "eva", From: start.Add(48 * time.Hour), Until: start.Add(50 * time.Hour)}},
	}
	from, to := start.Add(-24*time.Hour), start.Add(14*24*time.Hour)
	all := scheduleEvents(sc, "", from, to)
	var sum []string
	for _, e := range all {
		sum = append(sum, e.Summary)
	}
	if strings.Join(sum, "|") != "On call: ana|On call: eva|On call: ana|On call: ben" {
		t.Fatalf("events: %v", sum)
	}
	if !all[0].Start.Equal(start) || !all[1].Start.Equal(start.Add(48*time.Hour)) || !all[1].End.Equal(start.Add(50*time.Hour)) {
		t.Fatalf("times: %+v", all[:2])
	}
	if all[0].UID == all[2].UID || !strings.HasSuffix(all[0].UID, "@flotila") {
		t.Fatalf("uids: %s %s", all[0].UID, all[2].UID)
	}
	again := scheduleEvents(sc, "", from, to)
	if again[0].UID != all[0].UID {
		t.Fatal("uids differ between runs")
	}
	ben := scheduleEvents(sc, "ben", from, to)
	if len(ben) != 1 || ben[0].Summary != "On call: shop/primary" || !ben[0].Start.Equal(start.Add(7*24*time.Hour)) || !ben[0].End.Equal(to) {
		t.Fatalf("ben: %+v", ben)
	}

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cal := writeCalendar("On call: shop/primary", all, now)
	if !strings.HasPrefix(cal, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n") || !strings.HasSuffix(cal, "END:VCALENDAR\r\n") {
		t.Fatalf("calendar: %q", cal)
	}
	for _, want := range []string{"X-WR-CALNAME:On call: shop/primary\r\n", "DTSTART:20261207T090000Z\r\n", "DTEND:20261209T090000Z\r\n",
		"DTSTAMP:20261206T120000Z\r\n", "SUMMARY:On call: eva\r\n", `DESCRIPTION:Schedule shop/primary\, weekly\, day.`, "TRANSP:TRANSPARENT\r\n"} {
		if !strings.Contains(cal, want) {
			t.Errorf("no %q in\n%s", want, cal)
		}
	}
	if n := strings.Count(cal, "BEGIN:VEVENT\r\n"); n != 4 || strings.Count(cal, "END:VEVENT\r\n") != 4 {
		t.Fatalf("%d events", n)
	}
	if strings.Contains(strings.ReplaceAll(cal, "\r\n", ""), "\n") {
		t.Fatal("a bare LF")
	}
}

// The calendar's window is minute by minute over 97 days: keep it fast.
func BenchmarkCalendarShifts(b *testing.B) {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	sc := &store.Schedule{TimeZone: "Europe/Bratislava", Layers: []store.Layer{
		{Users: []string{"ana", "ben", "cyril"}, Start: start, RotationDays: 7},
		{Name: "nights", Users: []string{"dora"}, Start: start, RotationDays: 1, Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "22:00", To: "06:00"},
	}}
	from, to := calendarWindow(start)
	for b.Loop() {
		scheduleEvents(sc, "", from, to)
	}
}
