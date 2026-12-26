package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCronHistoryBounds(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	h := &CronHistory{Since: now.Add(-40 * 24 * time.Hour)}
	h.Put(CronRun{ID: "old", Started: now.Add(-31 * 24 * time.Hour), Status: "succeeded"}, now)
	if len(h.Runs) != 0 {
		t.Fatal("a run older than 30 days kept")
	}
	long := strings.Repeat("x", 5000)
	for i := range 400 {
		h.Put(CronRun{ID: fmt.Sprint(i), Started: now.Add(-time.Duration(400-i) * time.Minute), Status: "failed",
			Error: long, Log: long}, now)
	}
	if len(h.Runs) > MaxCronRuns {
		t.Fatalf("%d runs kept", len(h.Runs))
	}
	if h.Runs[0].ID != "399" {
		t.Fatalf("newest first: %s", h.Runs[0].ID)
	}
	if len(h.Runs[0].Log) != MaxCronLog || len(h.Runs[0].Error) != MaxCronError {
		t.Fatalf("log %d, error %d", len(h.Runs[0].Log), len(h.Runs[0].Error))
	}
	if h.Runs[CronRunsWithLog].Log != "" {
		t.Fatal("a log kept on an older run")
	}
	b, _ := json.Marshal(h)
	if len(b) > CronRunsBudget {
		t.Fatalf("%d bytes", len(b))
	}
	// Replacing a run keeps one copy.
	n := len(h.Runs)
	h.Put(CronRun{ID: "399", Started: h.Runs[0].Started, Status: "succeeded"}, now)
	if len(h.Runs) != n || h.Find("399").Status != "succeeded" {
		t.Fatal("put did not replace")
	}
}

func TestCronRunDuration(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r := CronRun{Started: now.Add(-time.Hour), Status: "running"}
	if r.Duration(now) != time.Hour || r.Final() {
		t.Fatal("running")
	}
	r.Status, r.Finished = "succeeded", now.Add(-50*time.Minute)
	if r.Duration(now) != 10*time.Minute || !r.Final() {
		t.Fatal("finished")
	}
	r.Finished = time.Time{}
	if r.Duration(now) != 0 {
		t.Fatal("final without an end")
	}
}

func TestCronRunsPath(t *testing.T) {
	if p := cronRunsPath("shop--prod--web", "cleanup"); p != "flotila/cron-runs/shop--prod--web/cleanup" {
		t.Fatal(p)
	}
	long := strings.Repeat("a", 120)
	if p := cronRunsPath(long, "cleanup"); len(p) > 128 || !strings.HasSuffix(p, "/cleanup") {
		t.Fatal(p)
	}
}

func TestCronChainMarksEviction(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	st := &CronChainState{Spec: "a:success", Since: t0}
	for i := range MaxCronChainMarks + 5 {
		end := t0.Add(time.Duration(i+1) * time.Minute)
		st.Add(CronChainMark{Entry: "a", Run: fmt.Sprint(i), Ended: end, At: end.Add(time.Second)})
	}
	if len(st.Handled) != MaxCronChainMarks || st.Mark("a", "0") != nil || st.Mark("a", fmt.Sprint(MaxCronChainMarks+4)) == nil {
		t.Fatalf("marks %d", len(st.Handled))
	}
	// the dropped runs (0-4) are before Since now: never started again
	if !st.Since.After(t0.Add(5 * time.Minute)) {
		t.Fatalf("since %v", st.Since)
	}
}
