package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestValidHeartbeat(t *testing.T) {
	c := &store.Check{Type: "heartbeat", Interval: 3600, Timeout: 10}
	if err := validCheck(c); err != nil || c.Grace != 300 || c.Timeout != 0 {
		t.Fatalf("%v %+v", err, c)
	}
	c = &store.Check{Type: "heartbeat"}
	if err := validCheck(c); err != nil || c.Interval != 86400 {
		t.Fatalf("default interval: %v %+v", err, c)
	}
	for _, bad := range []store.Check{
		{Type: "heartbeat", Target: "https://x"},
		{Type: "heartbeat", Interval: 10},
		{Type: "heartbeat", Interval: 3600, Grace: 8 * 86400},
		{Type: "http", Target: "https://x", Grace: 60},
	} {
		if err := validCheck(&bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestHeartbeatDeadline(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	c := &store.Check{Interval: 3600, Grace: 300, Created: t0}
	st := &store.CheckState{}
	if d := heartbeatDeadline(c, st); !d.Equal(t0.Add(65 * time.Minute)) {
		t.Fatalf("new: %v", d)
	}
	st.Add(store.CheckResult{Time: t0.Add(30 * time.Minute), OK: true, Ping: "success"})
	if d := heartbeatDeadline(c, st); !d.Equal(t0.Add(95 * time.Minute)) {
		t.Fatalf("after a ping: %v", d)
	}
	st.Add(store.CheckResult{Time: t0.Add(96 * time.Minute), Ping: "missed"})
	if d := heartbeatDeadline(c, st); !d.Equal(t0.Add(156 * time.Minute)) {
		t.Fatalf("after a miss: %v", d)
	}
	if lp := lastPing(st); !lp.Equal(t0.Add(30 * time.Minute)) {
		t.Fatalf("last ping %v", lp)
	}
	if !strings.HasPrefix(newPingToken(), "") || len(newPingToken()) != 36 {
		t.Fatal("token length")
	}
}
