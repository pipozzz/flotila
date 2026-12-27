package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestBackupRuns(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	kid := func(id string, at time.Time, status string, complete, failed int) *api.JobListStub {
		return &api.JobListStub{ID: id, ParentID: "p", Status: status, SubmitTime: at.UnixNano(),
			JobSummary: &api.JobSummary{Summary: map[string]api.TaskGroupSummary{"backup": {Complete: complete, Failed: failed}}}}
	}
	day := 24 * time.Hour
	// The newest run failed, the one before it succeeded; one is running.
	v := backupStatusView{Schedule: "0 3 * * *"}
	backupRuns(&v, []*api.JobListStub{
		kid("p/periodic-1", now.Add(-33*time.Hour), "dead", 1, 0),
		kid("p/periodic-2", now.Add(-9*time.Hour), "dead", 0, 1),
		kid("p/periodic-3", now.Add(-time.Minute), "running", 0, 0),
	}, now.Add(-10*day), now)
	if v.Last == nil || v.Last.Job != "p/periodic-2" || v.Last.Status != "failed" {
		t.Fatalf("last %+v", v.Last)
	}
	if v.LastSuccess != now.Add(-33*time.Hour).Format(time.RFC3339) || !v.Running {
		t.Fatalf("success %q running %v", v.LastSuccess, v.Running)
	}
	if v.Next != "2026-12-26T03:00:00Z" || v.Stale {
		t.Fatalf("next %q stale %v", v.Next, v.Stale)
	}
	// No success in over two days of a daily schedule: stale.
	v = backupStatusView{Schedule: "0 3 * * *"}
	backupRuns(&v, []*api.JobListStub{kid("p/periodic-1", now.Add(-3*day), "dead", 1, 0)}, now.Add(-10*day), now)
	if !v.Stale {
		t.Fatalf("not stale: %+v", v)
	}
	// Never run, registered an hour ago: not stale yet; three days ago: stale.
	v = backupStatusView{Schedule: "0 3 * * *"}
	if backupRuns(&v, nil, now.Add(-time.Hour), now); v.Stale || v.Last != nil {
		t.Fatalf("new job: %+v", v)
	}
	v = backupStatusView{Schedule: "0 3 * * *"}
	if backupRuns(&v, nil, now.Add(-3*day), now); !v.Stale {
		t.Fatalf("never ran: %+v", v)
	}
	// A bad schedule leaves next empty.
	v = backupStatusView{Schedule: "nope"}
	if backupRuns(&v, nil, time.Time{}, now); v.Next != "" || v.Stale {
		t.Fatalf("bad schedule: %+v", v)
	}
}

// A backup made after a failed repository test proves the repository.
func TestSucceededSince(t *testing.T) {
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for when, want := range map[string]bool{"2026-12-27T12:01:00Z": true, "2026-12-27T11:59:00Z": false, "": false} {
		if got := succeededSince(map[string]lastRun{"a": {Time: when}}, at); got != want {
			t.Errorf("%q: %v", when, got)
		}
	}
}
