package main

import (
	"strings"
	"testing"
	"time"
)

func TestPrintErrors(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	hourly := make([]int64, 168)
	hourly[167], hourly[160] = 8, 2
	var b strings.Builder
	printErrors(&b, errorList{Available: true, Counts: map[string]int{"open": 1, "resolved": 2}, Groups: []errorGroup{{
		ID: "3f9c0a1b2c3d4e5f", Service: "web", Title: "TypeError: x is undefined", Culprit: "load", Count: 10, Hourly: hourly,
		Status: "open", New: true, Regression: true, FirstSeen: now.Add(-50 * time.Hour), LastSeen: now.Add(-5 * time.Minute)}}}, now)
	out := b.String()
	for _, want := range []string{"3f9c0a1b2c3d4e5f", "[regression]", "at load; last 5m ago, first 2d ago", "1 open, 2 resolved, 0 ignored", "█"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if s := spark([]int64{0, 0, 1, 4}); s != "  ▂█" {
		t.Errorf("spark %q", s)
	}
}
