package app

import (
	"testing"
	"time"
)

func TestDigestLastDue(t *testing.T) {
	d := &Digest{Frequency: "weekly", Day: "monday", Hour: 9, TimeZone: "Europe/Bratislava", Channels: []string{"ops"}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	// Sunday 2026-12-20 12:00 UTC: the last Monday 9:00 CET = 2026-12-14 08:00 UTC.
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if got := d.LastDue(now); !got.Equal(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("weekly: %v", got)
	}
	// Monday 2026-12-21 08:30 UTC = 9:30 CET: due today.
	if got := d.LastDue(time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("weekly on the day: %v", got)
	}
	d = &Digest{Frequency: "daily", Hour: 7, Channels: []string{"ops"}}
	if got := d.LastDue(time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("daily before the hour: %v", got)
	}
	for _, bad := range []*Digest{{Frequency: "monthly", Channels: []string{"a"}}, {Frequency: "daily", Day: "monday", Channels: []string{"a"}},
		{Frequency: "weekly", Hour: 24, Channels: []string{"a"}}, {Frequency: "weekly", TimeZone: "Mars/Base", Channels: []string{"a"}}, {Frequency: "weekly"}} {
		if bad.Validate() == nil {
			t.Errorf("valid: %+v", bad)
		}
	}
}
