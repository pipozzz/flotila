package store

import (
	"testing"
	"time"
)

func TestAccessState(t *testing.T) {
	now := time.Now()
	r := &AccessRequest{Status: AccessPending, Created: now.Add(-time.Hour)}
	if !r.Open(now) || r.State(now) != "pending" || r.Active(now) {
		t.Fatal("pending")
	}
	r.Created = now.Add(-AccessPendingFor - time.Minute)
	if r.Open(now) || r.State(now) != "expired" {
		t.Fatal("lapsed")
	}
	r.Status, r.Until = AccessApproved, now.Add(time.Hour)
	if !r.Active(now) || r.State(now) != "approved" {
		t.Fatal("active")
	}
	if r.Active(now.Add(2*time.Hour)) || r.State(now.Add(2*time.Hour)) != "expired" {
		t.Fatal("ended")
	}
	r.Status = AccessRevoked
	if r.Active(now) || r.State(now) != AccessRevoked {
		t.Fatal("revoked")
	}
}
