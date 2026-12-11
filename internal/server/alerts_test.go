package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestEvalAlerts(t *testing.T) {
	st := &store.NotifyState{}
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	down := condition{Key: "service_down/shop--prod--web/web", Event: "service_down", Name: "shop--prod--web", Project: "shop",
		Detail: "service web: 1 of 3 instances running", For: 3 * time.Minute}
	crash := condition{Key: "crash_loop/abc/app", Event: "crash_loop", Name: "shop--prod--web", Detail: "restarted"}
	disk := condition{Key: "disk_high/n1/sda1", Event: "disk_high", Name: "node n1", Detail: "95% full", For: 5 * time.Minute}

	step := func(at time.Duration, conds []condition, unknown ...string) (bool, []event) {
		return evalAlerts(st, conds, unknown, t0.Add(at))
	}
	// New conditions are pending; one without a delay fires at once.
	if ch, out := step(0, []condition{down, crash, disk}); !ch || len(out) != 1 || out[0].Event != "crash_loop" {
		t.Fatalf("first check: %v %+v", ch, out)
	}
	// Nothing new: no write, nothing sent.
	if ch, out := step(time.Minute, []condition{down, crash, disk}); ch || len(out) != 0 {
		t.Fatalf("unchanged: %v %+v", ch, out)
	}
	// After 3 minutes the service alert fires, once.
	if _, out := step(3*time.Minute, []condition{down, crash, disk}); len(out) != 1 || out[0].Event != "service_down" || out[0].Resolved {
		t.Fatalf("service_down: %+v", out)
	}
	if _, out := step(4*time.Minute, []condition{down, crash, disk}); len(out) != 0 {
		t.Fatalf("fired twice: %+v", out)
	}
	// Prometheus unreachable: disk stays pending (no resolve, no reset);
	// the service recovers and the crash loop ends: both resolve.
	_, out := step(6*time.Minute, nil, "memory_high/", "disk_high/")
	if len(out) != 2 || !out[0].Resolved || !out[1].Resolved {
		t.Fatalf("resolve: %+v", out)
	}
	for _, e := range out {
		if e.Event == "service_down" && !strings.Contains(e.Detail, "(for 6m0s)") {
			t.Errorf("resolved detail %q", e.Detail)
		}
		if !strings.Contains(e.text(), "resolved") || !strings.HasPrefix(e.text(), "✅") {
			t.Errorf("text %q", e.text())
		}
	}
	if _, ok := st.Pending[disk.Key]; !ok {
		t.Fatal("disk pending lost while its source was unknown")
	}
	// Disk is still full once Prometheus answers: it fires (pending since t0).
	if _, out := step(7*time.Minute, []condition{disk}); len(out) != 1 || out[0].Event != "disk_high" || !strings.HasPrefix(out[0].text(), "🚨") {
		t.Fatalf("disk: %+v", out)
	}
	// A condition that clears before its time is forgotten without a message.
	step(8*time.Minute, []condition{disk, down})
	if _, out := step(9*time.Minute, []condition{disk}); len(out) != 0 || st.Pending[down.Key] != (time.Time{}) {
		t.Fatalf("short blip: %+v %v", out, st.Pending)
	}
}
