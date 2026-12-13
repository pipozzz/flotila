package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestDrillSnapshot(t *testing.T) {
	out := "Fatal-free noise\nflotila: snapshot [{\"time\":\"2026-12-13T11:55:12.70Z\",\"short_id\":\"3364c8f6\",\"id\":\"3364c8f6d8\"}]\n-rw-r--r-- dump.pgc\n"
	id, at := drillSnapshot(out)
	if id != "3364c8f6" || !at.Equal(time.Date(2026, 12, 13, 11, 55, 12, 700000000, time.UTC)) {
		t.Fatalf("got %q %v", id, at)
	}
	if id, _ := drillSnapshot("flotila: no backup of x yet\n"); id != "" {
		t.Fatalf("no snapshot line: %q", id)
	}
}

func TestDrillsAdd(t *testing.T) {
	d := &store.Drills{DB: "x"}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range store.DrillKeep + 5 {
		d.Add(store.DrillRun{Job: fmt.Sprint(i), Finished: base.Add(time.Duration(i) * time.Hour)})
	}
	// An older run recorded late lands in its place.
	d.Add(store.DrillRun{Job: "late", Finished: base.Add(20*time.Hour + time.Minute)})
	if len(d.Runs) != store.DrillKeep || d.Runs[0].Job != "24" || !d.Has("late") || d.Has("0") {
		t.Fatalf("runs: %d, first %s", len(d.Runs), d.Runs[0].Job)
	}
	for i := 1; i < len(d.Runs); i++ {
		if d.Runs[i].Finished.After(d.Runs[i-1].Finished) {
			t.Fatalf("not newest first at %d", i)
		}
	}
	if s := lastChars(strings.Repeat("é", 10), 5); !strings.HasPrefix(s, "…") || len(s) > 8 {
		t.Fatalf("lastChars: %q", s)
	}
}
