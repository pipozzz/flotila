package main

import (
	"testing"
	"time"
)

func TestParseAt(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"2026-12-24T02:00:00Z": time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC),
		"2h":                   now.Add(2 * time.Hour),
		"+90m":                 now.Add(90 * time.Minute),
	} {
		got, err := parseAt(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", in, got, err, want)
		}
	}
	if got, err := parseAt("2026-12-24 02:00", now); err != nil || got.Hour() != 2 || got.Location() != time.Local {
		t.Errorf("local: %v %v", got, err)
	}
	for _, in := range []string{"", "tomorrow", "-2h", "0s"} {
		if _, err := parseAt(in, now); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
