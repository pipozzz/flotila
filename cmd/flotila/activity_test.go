package main

import (
	"strings"
	"testing"
	"time"
)

func TestPrintActivity(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)
	var b strings.Builder
	printActivity(&b, activityPage{Next: "abc", Items: []activityItem{
		{Time: t0, Kind: "deploy", Title: "Deployed (version 3)", By: "ann", Commit: "0123456789", Changes: []string{"image"}, ChangesMore: 2},
		{Time: t0.Add(-time.Hour), Kind: "env", Title: "Env changed (version 2)", Added: []string{"A", "B"}, Removed: []string{"C"}},
		{Time: t0.Add(-24 * time.Hour), Kind: "build_failed", Title: "Build failed", Detail: "build 1 of main"},
	}}, time.UTC)
	out := b.String()
	for _, want := range []string{"Wed 2 Dec 2026\n", "09:30  deploy         Deployed (version 3) by ann", "commit 0123456", "changed image and 2 more",
		"+A +B", "-C", "\nTue 1 Dec 2026\n", "build 1 of main", "flotila activity -before abc"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	b.Reset()
	printActivity(&b, activityPage{}, time.UTC)
	if b.String() != "(no activity)\n" {
		t.Errorf("empty: %q", b.String())
	}
}
